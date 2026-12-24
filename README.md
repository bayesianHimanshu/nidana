# Nidana

When an alert fires, a read-only agent works out what changed, what is
affected, the likely cause and which team should act. Every claim it makes
comes with evidence.

It runs against a made-up online shop on Kubernetes. We plant the faults
ourselves, so we can score how often the agent gets the answer right.

Status: early. It can look up what changed on a service and who owns it. It
does not work out a cause yet.

## Try it

You need Go and bash. In one terminal, start a stand-in for ServiceNow and the
two collectors. Ctrl+C stops all three.

```
make dev
```

In another terminal, ask what changed on checkout in the last week:

```
$ go run ./cmd/nidana investigate -window 168h checkout
Service: checkout
Window:  2026-12-17 16:48:19 to 2026-12-24 16:48:19 UTC (168h)

Owner
  [E3] Checkout, on call: checkout-oncall@shop.example

Changes, newest first
  [E1] CHG0030013  config   2026-12-21 16:48:19 to 2026-12-21 16:53:19 UTC
  [E2] CHG0030008  release  2026-12-17 17:48:19 to 2026-12-17 18:33:19 UTC

Cause: not worked out yet. This brief only lists what was found.
Saved: runs/20261224T164819Z-checkout
```

E1, E2 and E3 are pieces of evidence. The folder has the full record behind
each one in `evidence.json`, and `run.json` says what was asked and what could
not be checked. Flags go before the service name.

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
