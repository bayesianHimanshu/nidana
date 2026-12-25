package main

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/database"
)

// declinedToken is a payment token that is always declined.
const declinedToken = "tok_declined"

// The reasons a charge can be refused.
const (
	errDeclined = database.Refused("the payment was declined")
	errConflict = database.Refused("this order was already charged a different amount")
)

// ledger remembers every charge, so that no order is charged twice. The data
// is in Postgres, so any number of pods can work on it at once.
type ledger struct {
	db *database.DB
}

// charge takes amount for an order. If the order was already charged, it
// returns that charge and isNew is false.
func (l *ledger) charge(ctx context.Context, orderID string, amount int64, token string) (c api.Charge, isNew bool, err error) {
	err = l.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if token != declinedToken {
			c = api.Charge{ChargeID: "ch_" + rand.Text(), OrderID: orderID, AmountCents: amount}
			// If another transaction is charging the same order right now, this
			// waits for it to end.
			added, err := tx.Exec(ctx, `
				INSERT INTO charges (order_id, charge_id, amount_cents)
				VALUES ($1, $2, $3)
				ON CONFLICT (order_id) DO NOTHING`, c.OrderID, c.ChargeID, c.AmountCents)
			if err != nil {
				return err
			}
			if added.RowsAffected() == 1 {
				isNew = true
				return nil
			}
		}

		// The order was charged before, or the token is declined. An order that
		// was charged before stays charged, whatever the token is now.
		c = api.Charge{OrderID: orderID}
		err := tx.QueryRow(ctx, `
			SELECT charge_id, amount_cents
			FROM charges WHERE order_id = $1`, orderID).Scan(&c.ChargeID, &c.AmountCents)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errDeclined
		case err != nil:
			return err
		case c.AmountCents != amount:
			return errConflict
		}
		return nil
	})
	if err != nil {
		return api.Charge{}, false, err
	}
	return c, isNew, nil
}
