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

## The shop

The made-up shop that Nidana will investigate is five small services and a
Postgres database. Start them with `make dev-shop`, which needs nerdctl. It can
run beside `make dev`. `make dev-traffic` sends it customers. See
[shop/README.md](shop/README.md), which also says how to read its metrics.

## Check it

```
make check
```

The shop's tests need a real Postgres. `make check` and `make test` start one in
a container and remove it afterwards, so plain `go test ./...` fails with a
message that says so. To use your own, see `scripts/with-postgres.sh`.

## Run it on Kubernetes

This runs fakesnow and the two collectors in a namespace called `nidana`, and
the shop in a namespace called `shop`. Prometheus is in `monitoring`, and the
made-up customers are in `traffic`. You need nerdctl with BuildKit, kubectl,
and a cluster whose workers are Multipass VMs called `w1` and `w2`, with a
storage class called `local-path`. There is no registry: our images are copied
to the VMs. Only Postgres and Prometheus come from Docker Hub.

```
make images              # build all nine images, tagged with the current commit
make load                # copy them to w1 and w2
make deploy              # deploy Nidana and wait until it is ready
make shop-secret         # make up the shop's database passwords; needed only once
make deploy-shop         # the same as deploy, for the shop
make deploy-monitoring   # Prometheus, which collects the shop's metrics
make deploy-traffic      # customers, who visit the shop from then on
make forward             # reach both collectors from this machine; Ctrl+C stops
make forward-shop        # reach the shop at http://127.0.0.1:8090; Ctrl+C stops
make forward-monitoring  # reach Prometheus at http://127.0.0.1:9090; Ctrl+C stops
```

While `make forward` runs, `nidana investigate` works as above, in another
terminal. Stop `make dev` first, because both use ports 8081 and 8082. For
the same reason, stop `make dev-shop` before `make forward-shop`.

- `make images` refuses to run with uncommitted changes, so a tag always
  matches its code.
- `make load`, `deploy`, `deploy-shop` and `deploy-traffic` use the current commit
  as the tag. If you have committed since you built, build and load again, or name
  the older tag: `make deploy TAG=<commit>`.
- The cluster is always the one in `~/.kube/nidana.conf`. To use another file:
  `make deploy KUBECONFIG_FILE=<file>`.
- `make undeploy` deletes the `nidana` namespace and everything in it.
- `make undeploy-shop` does the same for the `shop` namespace. **That deletes
  the shop's database too:** all stock, reservations, charges and passwords. Run
  `make shop-secret` again before the next `make deploy-shop`.
- `make undeploy-monitoring` deletes the `monitoring` namespace. **That deletes
  all metrics collected so far.** They are kept for 7 days, or 1 GB if that is
  reached first.
- `make undeploy-traffic` stops the customers, and deletes nothing of the shop.
- To change what Prometheus does, edit `monitoring/prometheus.yml` and run
  `make deploy-monitoring` again. It checks the file, then starts a new pod. For
  that short time, no metrics are collected.
- If you deployed the shop before it had `monitoring-access.yaml`, run
  `make deploy-shop` again, or Prometheus may not look for its pods.
- `make shop-secret` never changes passwords that exist. Do not delete only the
  Secret `shop-postgres`: Postgres sets its passwords once, when its volume is
  empty, so new ones would not work.

If a pod shows `ErrImageNeverPull`, the image with that tag is not on the node
the pod runs on. The deploy targets print the tag. Run `make load` for that tag,
and the pod starts by itself soon after.

fakesnow works out its dates when it starts, so after a few days its "recent"
changes are no longer recent. Restart it to make them recent again:

```
kubectl --kubeconfig ~/.kube/nidana.conf -n nidana rollout restart deployment/fakesnow
```

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
