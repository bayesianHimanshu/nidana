package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bayesianHimanshu/nidana/shop/internal/database/dbtest"
)

// newLoggedServer returns a server with the starting stock, and its log.
func newLoggedServer(t *testing.T) (*server, *pgxpool.Config, *bytes.Buffer) {
	t.Helper()
	config := dbtest.New(t)
	logs := &bytes.Buffer{}
	s := openServer(t, config, long, slog.New(slog.NewJSONHandler(logs, nil)))
	s.db.Prepare(t.Context(), slog.New(slog.DiscardHandler), schema)
	return s, config, logs
}

func TestRestock(t *testing.T) {
	s, config, logs := newLoggedServer(t)
	// lamp is above its starting count, as after a restock and then a release.
	setStock(t, config, map[string]int{"mug": 0, "poster": 24, "lamp": 45})
	s.stock.restock(t.Context(), s.log)
	for product, want := range map[string]int{"mug": 40, "poster": 25, "lamp": 45, "tshirt": 60} {
		wantLeft(t, s, product, want)
	}
	if n := strings.Count(logs.String(), `"msg":"restocked"`); n != 2 {
		t.Errorf("%d products logged as restocked, want 2:\n%s", n, logs)
	}
}

// waitForLock waits until n transactions in this database wait for a row.
func waitForLock(t *testing.T, conn *pgx.Conn, n int) {
	t.Helper()
	for {
		var waiting int
		err := conn.QueryRow(t.Context(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The count goes up while restocking waits for the row. Restocking saw the old,
// low count first, but must not put the count back down.
func TestRestockNeverLowersACount(t *testing.T) {
	s, config, _ := newLoggedServer(t)
	setStock(t, config, map[string]int{"mug": 10})
	other, err := dbtest.Connect(t, config).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(t.Context(), "UPDATE stock SET remaining = 45 WHERE product_id = 'mug'"); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Go(func() { s.stock.restock(t.Context(), s.log) })
	waitForLock(t, dbtest.Connect(t, config), 1)
	if err := other.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	wantLeft(t, s, "mug", 45)
}

// Two pods restock all the time while orders come and go in both. A deadlock
// would show up as a failed request or a warning.
func TestRestockDuringOrdersInTwoPods(t *testing.T) {
	first, config, logs := newLoggedServer(t)
	secondLogs := &bytes.Buffer{}
	second := openServer(t, config, long, slog.New(slog.NewJSONHandler(secondLogs, nil)))
	pods := []*server{first, second}
	products := []string{"mug", "lamp", "poster"}

	ctx, stop := context.WithCancel(t.Context())
	var restocking, orders sync.WaitGroup
	for _, pod := range pods {
		restocking.Go(func() {
			for ctx.Err() == nil {
				pod.stock.restock(ctx, pod.log)
			}
		})
	}
	quiet := slog.New(slog.DiscardHandler)
	for i := range 6 {
		orders.Go(func() {
			// The same database as a pod, but without the requests in its log.
			pod := &server{db: pods[i%2].db, stock: pods[i%2].stock, metrics: pods[i%2].metrics, log: quiet}
			for n := range 60 {
				id := fmt.Sprintf("order-%d-%d", i, n)
				if status, code := reserve(pod, id, products[n%3], 20); status != http.StatusCreated && status != http.StatusConflict {
					t.Errorf("reserve = %d %s, want 201 or 409", status, code)
				}
				if n%2 == 0 {
					if status, _ := send(pod, "DELETE", "/reservations/"+id, ""); status != http.StatusNoContent {
						t.Errorf("release = %d, want 204", status)
					}
				}
			}
		})
	}
	orders.Wait()
	stop()
	restocking.Wait()

	all := logs.String() + secondLogs.String()
	if strings.Contains(all, "not restocked") {
		t.Errorf("restocking failed:\n%s", all)
	}
	first.stock.restock(t.Context(), quiet)
	for product, start := range map[string]int{"mug": 40, "lamp": 40, "poster": 25} {
		var left int
		if err := dbtest.Connect(t, config).QueryRow(t.Context(), "SELECT remaining FROM stock WHERE product_id = $1", product).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left < start {
			t.Errorf("%s left = %d, want at least %d", product, left, start)
		}
	}
}

func TestRestockWithoutADatabase(t *testing.T) {
	var logs bytes.Buffer
	s := openServer(t, dbtest.Down(t, dbtest.Server(t)), long, slog.New(slog.NewJSONHandler(&logs, nil)))
	s.stock.restock(t.Context(), s.log)
	s.stock.restock(t.Context(), s.log)
	if n := strings.Count(logs.String(), "not restocked; will try again"); n != 2 || !strings.Contains(logs.String(), "cannot connect") {
		t.Errorf("want one line for each round, that says how it failed, got:\n%s", &logs)
	}
}

func TestRestockingWaitsForTheSchema(t *testing.T) {
	var logs bytes.Buffer
	s := openServer(t, dbtest.Down(t, dbtest.Server(t)), long, slog.New(slog.NewJSONHandler(&logs, nil)))
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	s.background(ctx, time.Millisecond)
	if !strings.Contains(logs.String(), "database not ready") || strings.Contains(logs.String(), "restock") {
		t.Errorf("want attempts to apply the schema and no restocking, got:\n%s", &logs)
	}
}

// SIGTERM cancels the context. Here it arrives while restocking waits for a row.
func TestRestockingStopsInTheMiddle(t *testing.T) {
	s, config, logs := newLoggedServer(t)
	setStock(t, config, map[string]int{"mug": 1})
	other, err := dbtest.Connect(t, config).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(t.Context(), "SELECT 1 FROM stock WHERE product_id = 'mug' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		s.background(ctx, time.Millisecond)
		close(done)
	}()
	waitForLock(t, dbtest.Connect(t, config), 1)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("restocking did not stop within 5 seconds of being cancelled")
	}
	if strings.Contains(logs.String(), "not restocked") {
		t.Errorf("being stopped is not a failure, got:\n%s", logs)
	}
	if err := other.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantLeft(t, s, "mug", 1)
}
