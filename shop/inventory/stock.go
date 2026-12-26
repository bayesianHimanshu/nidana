package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/bayesianHimanshu/nidana/shop/internal/database"
)

// The reasons stock cannot be reserved.
const (
	errUnknownProduct = database.Refused("there is no such product")
	errOutOfStock     = database.Refused("not enough of this product left")
	errConflict       = database.Refused("this order already reserved something else, or was released")
)

// reservation is stock held for one order.
type reservation struct {
	product  string
	quantity int
}

// stock counts what is left and remembers what is held for each order. The
// data is in Postgres, so any number of pods can work on it at once.
//
// Every transaction locks the row of its own order first, if it has one, and the
// row of one product second, and then nothing more. So whoever holds a product never waits
// for anyone, and no two transactions can wait for each other forever.
type stock struct {
	db *database.DB
}

// reserve holds quantity of product for an order, and returns how many are
// left. Asking again for the same order changes nothing.
func (s *stock) reserve(ctx context.Context, orderID, product string, quantity int) (left int, err error) {
	err = s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error // this function's own, not the result of reserve
		if left, err = remaining(ctx, tx, product); err != nil {
			return err
		}

		// If another transaction is adding the same order right now, this waits
		// for it to end.
		added, err := tx.Exec(ctx, `
			INSERT INTO reservations (order_id, product_id, quantity)
			VALUES ($1, $2, $3)
			ON CONFLICT (order_id) DO NOTHING`, orderID, product, quantity)
		if err != nil {
			return err
		}
		if added.RowsAffected() == 0 { // the order is there already
			return checkSame(ctx, tx, orderID, product, quantity)
		}

		// Checking the count and lowering it is one statement. If another order
		// is changing this row, Postgres waits for it and then checks the new
		// count. So two orders cannot both take the last item.
		err = tx.QueryRow(ctx, `
			UPDATE stock SET remaining = remaining - $2
			WHERE product_id = $1 AND remaining >= $2
			RETURNING remaining`, product, quantity).Scan(&left)
		if errors.Is(err, pgx.ErrNoRows) {
			// Look again, because the count may be lower than it was above.
			if left, err = remaining(ctx, tx, product); err != nil {
				return err
			}
			return errOutOfStock // this also undoes the INSERT
		}
		return err
	})
	return left, err
}

// remaining returns how many of a product are left. It locks nothing.
func remaining(ctx context.Context, tx pgx.Tx, product string) (left int, err error) {
	err = tx.QueryRow(ctx, `SELECT remaining FROM stock WHERE product_id = $1`, product).Scan(&left)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errUnknownProduct
	}
	return left, err
}

// checkSame returns nil if the order holds exactly this already.
func checkSame(ctx context.Context, tx pgx.Tx, orderID, product string, quantity int) error {
	var same bool
	err := tx.QueryRow(ctx, `
		SELECT NOT released AND product_id = $2 AND quantity = $3
		FROM reservations WHERE order_id = $1`, orderID, product, quantity).Scan(&same)
	if err == nil && !same {
		return errConflict
	}
	return err
}

// release puts back what is held for an order, and returns what that was.
// Releasing twice changes nothing.
//
// If nothing is held, it remembers the release anyway. When checkout gives up
// on a slow reserve, its release can get here first. The late reserve must
// then fail, or it would hold stock for an order that does not exist.
func (s *stock) release(ctx context.Context, orderID string) (r reservation, err error) {
	err = s.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		added, err := tx.Exec(ctx, `
			INSERT INTO reservations (order_id, released)
			VALUES ($1, true)
			ON CONFLICT (order_id) DO NOTHING`, orderID)
		if err != nil || added.RowsAffected() == 1 { // 1: nothing was held
			return err
		}

		err = tx.QueryRow(ctx, `
			UPDATE reservations SET released = true
			WHERE order_id = $1 AND NOT released
			RETURNING product_id, quantity`, orderID).Scan(&r.product, &r.quantity)
		if errors.Is(err, pgx.ErrNoRows) { // released before
			return nil
		}
		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE stock SET remaining = remaining + $2
			WHERE product_id = $1`, r.product, r.quantity)
		return err
	})
	return r, err
}
