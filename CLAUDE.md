# Nidana: rules for Claude

Nidana is a read-only incident agent written in Go. It runs against a made-up
shop on Kubernetes, with faults we plant ourselves so we can score it. The
owner is learning Go and reviews every line: prefer simple, idiomatic code
over clever code.

## How we work

- Work one step at a time, on its own branch. Show a short plan first, then
  wait for an OK before changing anything.
- Commit only. Never push, open pull requests or merge.
- Run `make check` before every commit. Do not commit if it fails.
- Standard library only. Ask before adding any dependency. Two are approved so
  far, with what they need, and only for code in `shop/`:
  `github.com/jackc/pgx/v5` and `github.com/prometheus/client_golang`.
  `internal/boundary_test.go` keeps them out of Nidana's own code, which
  includes `internal/serve`.

## Keeping the answer hidden

- The agent and the collectors are read-only. They must never change the
  cluster or the shop.
- Nothing may import `internal/inject`, `internal/truth` or `internal/score`,
  directly or indirectly, except `cmd/injector`, `cmd/score` and those three
  packages themselves. `internal/boundary_test.go` enforces this.
- Commit messages, labels and made-up change records must not give a planted
  fault away.

## Environment and secrets

- Use `nerdctl`, not `docker`.
- Never commit keys, kubeconfig files or `.env` files. The OpenRouter key comes
  from an environment variable.
- Do not touch the owner's cluster or VMs unless the step says so.
- Made-up data only. Never mention a real company as a client or employer.
