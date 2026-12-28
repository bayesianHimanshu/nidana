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

To send steady traffic to it, in another terminal:

```
make dev-traffic
```

To run the shop on Kubernetes, see the [main README](../README.md).

## Traffic and restocking

`traffic` behaves like customers, and calls only storefront. It makes 2 visits a
second. Every visit lists the products, about one in five then orders one or two
of one product, and about 2% of those orders use `tok_declined`. That is about
24 orders a minute.

Visits start on schedule, even if earlier ones still wait. Otherwise a slow shop
would get less traffic, and hide its own problem. At most 50 can wait at once;
traffic counts the ones it skips because of that. It never sends an order again.
Once a minute it logs a summary.

Steady orders would empty the shop within minutes. So inventory runs with
`-restock-every 60s`, both in the cluster and in `make dev-shop`: products below
their starting count go back up to it. Without that flag, stock only goes down.
The starting counts are in `inventory/schema.sql`, and nowhere else.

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

## Metrics

Every service shows its metrics on `/metrics`, on its normal port:

| Metric | Labels | Which services |
|---|---|---|
| `shop_http_requests_total`, `shop_http_request_duration_seconds` | `method`, `route`, `status` | all |
| `shop_calls_total`, `shop_call_duration_seconds` | `target`, `outcome` | storefront, checkout |
| `shop_db_transactions_total`, `shop_db_transaction_duration_seconds` | `outcome` | inventory, payments |
| `shop_db_connections_in_use`, `shop_db_connections_limit` | | inventory, payments |
| `shop_orders_total` | `outcome` | checkout |

There are also the usual ones about the Go runtime (`go_...`) and the process
(`process_...`). Prometheus adds the labels `service` and `pod` to all of them.

- `route` is the pattern in the code, such as `/products/{id}`. All unknown paths
  together are `other`.
- `outcome` of a transaction is `success`, `refused` (such as out of stock), or
  one of the values of `how` in the table above.
- `outcome` of a call is `success`, `not sent`, `refused`, `bad answer`,
  `timed out`, `cut` or `cancelled`. **`refused` is any answer that is not a
  success.** It can be a declined payment, which is normal, or a 503 from a service
  that has lost its database, which is not. The `status` that the other service
  counted tells them apart.
- The edges of the histograms' buckets include every time limit in this file. Work
  that ran into a limit is in the bucket just above it.

### What normal looks like

`make deploy-monitoring` runs Prometheus, and `make forward-monitoring` makes it
reachable at http://127.0.0.1:9090. Paste a query there. All of them leave out
the health checks from Kubernetes, which would make a service look busy.

**Requests per second.** How busy each service is.

```promql
sum by (service) (rate(shop_http_requests_total{route!~"/healthz|/readyz"}[1m]))
```

**Share of 5xx answers.** 0 is none, 1 is all; 499 and 4xx do not count.

```promql
(
    sum by (service) (rate(shop_http_requests_total{route!~"/healthz|/readyz",status=~"5.."}[1m]))
  or
    0 * sum by (service) (rate(shop_http_requests_total{route!~"/healthz|/readyz"}[1m]))
)
/
sum by (service) (rate(shop_http_requests_total{route!~"/healthz|/readyz"}[1m]))
```

**95th percentile duration, in seconds.** 95% of requests were faster than this.

```promql
histogram_quantile(0.95, sum by (service, le) (rate(shop_http_request_duration_seconds_bucket{route!~"/healthz|/readyz"}[5m])))
```

**Failed calls per second, by target.** Which service has trouble with which
other one; add `outcome` to the `by` list to see how they failed.

```promql
sum by (service, target) (rate(shop_calls_total{outcome!="success"}[1m]))
```

**Database connections in use.** The most seen in the last minute, for each pod.
The limit is `shop_db_connections_limit`, which is 5; at the limit, requests wait.

```promql
max by (service, pod) (max_over_time(shop_db_connections_in_use[1m]))
```

`nidana investigate payments` shows such numbers for one service, by route and
outcome, next to what they usually are. See [State and numbers](../README.md#state-and-numbers).

With the default traffic and nothing wrong, they looked like this for five
minutes of `make dev-shop`. In the cluster, the durations will be different:

| Service | Requests a second | 5xx | 95th percentile | Failed calls a second | Connections in use |
|---|---|---|---|---|---|
| storefront | 2.3 to 2.6 | 0 | 0.02 | 0 to checkout, or 0.02 after a declined payment | |
| catalog | 2.3 to 2.6 | 0 | 0.001 | | |
| checkout | 0.3 to 0.6 | 0 | 0.02 | 0 to payments, or 0.02 after a declined payment | |
| payments | 0.3 to 0.6 | 0 | 0.01 | | 0 |
| inventory | 0.3 to 0.6 | 0 | 0.02 | | 0 |

### Reading them correctly

- **No data is not zero.** When a pod is deleted, its series end, and a query
  returns nothing for it. That does not mean "no errors". `up` also returns nothing
  then, not 0. `up` is 0 when the pod exists but does not answer Prometheus. To
  find a service that is gone, ask for it by name:
  `absent(up{service="payments"})` returns 1 if there is no such pod.
  After a pod goes, `rate` still finds its old samples for up to the length of the
  window.
- **The share of 5xx has three different answers.** A service that never sent a
  5xx has no such series, so the first part of the query finds nothing. The part
  after `or` fills in 0, but only for services that still have series. So the
  result is 0 for a service without errors, nothing for one that is gone, and
  `NaN` for one that is there but got no requests. A plain `or vector(0)` would show
  0 for all three.
- **`rate` misses the first 5xx.** A series for a new status first appears when the
  first such answer is counted, so it starts at 1 and not at 0. `rate` only sees
  what is added after the first scrape that has the series. If there was just one
  5xx, the share stays 0. The logs have it. Calls, transactions and orders do not have this problem: all of
  their outcomes start at 0.
- **A percentile of few requests is noisy.** At the default traffic there are about
  24 orders in 1 minute and 120 in 5 minutes. The slowest 5% of those are about 1
  and 6 orders. So in a 1-minute window, a single slow order would move the 95th
  percentile. That is why it uses 5 minutes, and even then small changes mean
  little. The other side is that a new problem takes longer to show, and stays
  visible for 5 minutes after it ends.
- **All routes together can hide one.** Most of storefront's requests list products.
  When payments does not answer, every order takes 2 seconds, but the 95th
  percentile of storefront hardly moves. Add `route` to the `by` list to see
  orders apart. checkout only gets orders, so there it shows.
- **A percentile is a guess within one bucket.** Prometheus only knows how many
  requests fell between two edges. Its answer can be anywhere between them.
- **Connections in use is a snapshot every 15 seconds.** Transactions take a few
  milliseconds, so it is normally 0. If it is not, they are taking long.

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
- **Restocking hides that.** It fills up products whatever the reason, so such
  held stock does not show as a product running out.
- **Everyone can read the metrics.** They are on the same port as the shop, so
  customers can open storefront's `/metrics` too. A real shop would not allow
  this: it would use a port of its own, that only Prometheus can reach.
- **Reservations and charges are never deleted.** Steady traffic adds about 35,000
  of each a day.
- **One Postgres.** There is no copy to take over and no backup.
- **Tables cannot change yet.** `schema.sql` only makes tables that are missing.
  Changing one that exists will need migrations.
- **Nothing is encrypted on the way,** neither between services nor to Postgres.
