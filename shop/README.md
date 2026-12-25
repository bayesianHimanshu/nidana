# shop

A made-up online shop: five small services that call each other over HTTP.
Nidana investigates it when something goes wrong.

It is not a real business. All names and data are made up, and no real money
moves. Stock and charges are in a Postgres database, so they survive a restart.

| Service | Port | What it does | Calls |
|---|---|---|---|
| storefront | 8090 | the only service customers call | catalog, checkout |
| catalog | 8091 | lists products and their prices | |
| checkout | 8092 | places orders | inventory, payments |
| payments | 8093 | charges orders, each only once | Postgres |
| inventory | 8094 | reserves and releases stock | Postgres |

One Postgres server has a database for inventory and one for payments. Each
service has its own role and password, and cannot read the other's data. It
makes its own tables when it starts, from its `schema.sql`.

## Try it

You need Go, bash and nerdctl. This starts the five services, and a Postgres
in a container on port 8095. Ctrl+C stops them all and deletes the data.

```
make dev-shop
```

In another terminal, list the products and order two mugs:

```
curl http://127.0.0.1:8090/products
curl -i http://127.0.0.1:8090/orders \
  -d '{"product_id":"mug","quantity":2,"payment_token":"tok_ok"}'
```

Prices are in cents. A payment token is any made-up value that starts with
`tok_`. `tok_declined` is always declined. Never send a card number.

A service that stops is started again, so you can try what a restart does:

```
pkill -f bin/dev-shop/inventory
```

You can also stop Postgres and start it again. `make dev-shop` prints the
commands. Orders fail with 503 meanwhile, and work again afterwards, with the
same stock.

To run the shop on Kubernetes, see the [main README](../README.md).

## Follow one order

storefront gives every request an ID, sends it back in the `X-Request-ID`
header, and passes it to the other services. Search the logs for it to see
everything that happened to one order.

## What the answers mean

| Status | Meaning |
|---|---|
| 201 | the order was placed |
| 400 | the request is wrong; for example, it includes a price |
| 402 | the payment was declined |
| 404 | there is no such product |
| 409 | not enough stock |
| 502 | a service gave an answer we did not expect |
| 503 | a service or its database is down; nothing was charged |
| 504 | a service is too slow |

The logs also show 499 when the customer left before the answer.

The body has a code in `error`. Two codes mean we are not sure:

- `payment_unknown`: the order was not placed, but the customer may have been
  charged. checkout logs `charge outcome unknown` as an ERROR.
- `order_unknown`: the order may have been placed. storefront logs
  `order outcome unknown` as an ERROR.

## How long services wait

| Caller | Call | Waits |
|---|---|---|
| storefront | catalog | 1s |
| storefront | checkout | 5s |
| checkout | reserve stock | 1s |
| checkout | charge | 2s |
| checkout | release stock | 1s |

| inventory | its database | 0.7s |
| payments | its database | 1.5s |

checkout can take 4 seconds in total, so storefront waits longer than that.
Once a charge has started, it goes on even if the customer leaves.

The database limits include waiting for a free connection. They are shorter
than checkout's waits, so checkout still hears what happened.

## When the database fails

The service logs `database failed` as an ERROR, with the request ID and how it
failed in the field `how`:

| `how` | Meaning | inventory answers | payments answers |
|---|---|---|---|
| `cannot connect` | Postgres is down or does not answer | 503 `service_down` | 503 `service_down` |
| `no free connection in time` | all 5 connections of this pod are busy | the same | the same |
| `statement or lock too slow` | connected, but it took too long | the same | the same |
| `other` | such as a connection that broke halfway | the same | the same |
| `commit unclear` | we asked to keep the change and got no clear answer | 500 `service_error` | 500 `payment_unknown` |

503 `service_down` is a promise that nothing was changed. checkout then knows
that the customer was not charged.

`/healthz` says that the program runs, and does not look at Postgres: a restart
does not repair a database. `/readyz` says no until the tables exist. After
that it keeps saying yes, even if Postgres goes down. All pods use the same
Postgres, so another pod could not do better, and callers get a clear answer
instead of no connection.

## Known limits

- **A customer can pay twice.** If the answer is `payment_unknown` or
  `order_unknown`, the customer may already have been charged. If they order
  again, that is a new order with a new ID, so payments charges it too. The
  usual fix is an idempotency key: the customer's side makes up a key for the
  order and sends the same key on every retry, so the shop can see that it is
  the same order. The shop does not have this yet.
- **Orders are not stored.** checkout only logs them.
- **Stock can stay held for an order that does not exist.** If releasing it
  fails, checkout logs `stock not released` as an ERROR, and nothing tries
  again. A restart does not bring the stock back. The usual fix is a background
  job that finds old reservations with no order and releases them. The shop does
  not have this yet.
- **One Postgres.** There is no copy to take over and no backup.
- **Tables cannot change yet.** `schema.sql` only makes tables that are missing.
  Changing one that exists will need migrations.
- **Nothing is encrypted on the way,** neither between services nor to Postgres.
