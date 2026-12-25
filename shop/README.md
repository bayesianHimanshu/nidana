# shop

A made-up online shop: five small services that call each other over HTTP.
Nidana investigates it when something goes wrong.

It is not a real business. All names and data are made up, and no real money
moves. Everything is kept in memory, so a restart brings back all the stock and
forgets every charge.

| Service | Port | What it does | Calls |
|---|---|---|---|
| storefront | 8090 | the only service customers call | catalog, checkout |
| catalog | 8091 | lists products and their prices | |
| checkout | 8092 | places orders | inventory, payments |
| payments | 8093 | charges orders, each only once | |
| inventory | 8094 | reserves and releases stock | |

## Try it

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
| 503 | a service is down |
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

checkout can take 4 seconds in total, so storefront waits longer than that.
Once a charge has started, it goes on even if the customer leaves.

## Known limits

- **A customer can pay twice.** If the answer is `payment_unknown` or
  `order_unknown`, the customer may already have been charged. If they order
  again, that is a new order with a new ID, so payments charges it too. The
  usual fix is an idempotency key: the customer's side makes up a key for the
  order and sends the same key on every retry, so the shop can see that it is
  the same order. The shop does not have this yet.
- **Orders are not stored.** checkout only logs them.
- **One pod per service.** Two inventory pods would each count the stock on
  their own and could sell the same item twice.
