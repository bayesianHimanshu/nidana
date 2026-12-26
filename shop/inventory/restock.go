package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// restockEvery restocks at this interval until ctx is cancelled. The first
// time is after one interval. If several pods do this, that is harmless.
func (s *stock) restockEvery(ctx context.Context, log *slog.Logger, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.restock(ctx, log)
		case <-ctx.Done():
			return
		}
	}
}

// restock brings every product that is below its starting count back up to it.
// It only logs what goes wrong, because the next round tries again.
func (s *stock) restock(ctx context.Context, log *slog.Logger) {
	products, err := s.startingProducts(ctx)
	if err != nil {
		if ctx.Err() == nil { // otherwise we are only being stopped
			log.Warn("not restocked; will try again", "error", err)
		}
		return
	}
	for _, product := range products {
		from, to, err := s.refill(ctx, product)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Warn("not restocked; will try again", "product_id", product, "error", err)
		case to > from:
			log.Info("restocked", "product_id", product, "from", from, "to", to)
		}
	}
}

func (s *stock) startingProducts(ctx context.Context) (products []string, err error) {
	err = s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT product_id FROM starting_stock ORDER BY product_id`)
		if err != nil {
			return err
		}
		products, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return products, err
}

// refill brings one product back up to its starting count, and returns its
// count before and after. Both are 0 if there was nothing to do.
//
// It has a transaction of its own, so that it holds one product and then waits
// for nothing more, like every order. One UPDATE for all products would hold
// several, and two pods could then wait for each other forever.
func (s *stock) refill(ctx context.Context, product string) (from, to int, err error) {
	err = s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// If an order is changing this row, Postgres waits for it and then
		// checks the new count. So this never lowers a count.
		err := tx.QueryRow(ctx, `
			UPDATE stock SET remaining = starting_stock.quantity
			FROM starting_stock
			WHERE stock.product_id = $1
				AND starting_stock.product_id = stock.product_id
				AND stock.remaining < starting_stock.quantity
			RETURNING old.remaining, new.remaining`, product).Scan(&from, &to)
		if errors.Is(err, pgx.ErrNoRows) { // it has enough
			return nil
		}
		return err
	})
	return from, to, err
}
