# Nidana

When an alert fires, a read-only agent works out what changed, what is
affected, the likely cause and which team should act. Every claim it makes
comes with evidence.

It runs against a made-up online shop on Kubernetes. We plant the faults
ourselves, so we can score how often the agent gets the answer right.

Status: early. It can look up what changed on a service, who owns it, whether it
answers, its most important numbers, and what its pods wrote to their logs. It can then ask Claude once for the likely
cause, and check that the evidence behind the answer exists.

## Try it

You need Go and bash. In one terminal, start a stand-in for ServiceNow and the
four collectors. Ctrl+C stops them all.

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

If Prometheus has data about the shop, there are two more sections after the
owner. This is payments in normal times, 37 minutes after Prometheus started:

```
State at 2026-12-26 10:10:47 UTC
  [E3] payments-local: answering

Numbers: the last 5m, then usual (lowest to highest) from up to 6 earlier values
  Requests it answers: POST /charges
    [E4] requests a second  0.47                        usual 0.41 (0.37 to 0.47)
    [E5] 5xx answers        0%                          usual 0% (always)
    [E6] 95th percentile    5ms to 10ms (140 requests)  usual 5ms to 10ms (always)
  Failed calls it makes, a second
    Prometheus has no calls made by it in this window
  Calls made to it, a second, counted by the caller
    [E7] from checkout, refused  0.014  usual 0.007 (0.004 to 0.014)
    [E8] from checkout, success  0.46   usual 0.41 (0.35 to 0.47)
    [E9-E13] from checkout, bad answer, cancelled, cut, not sent, timed out: 0 now and in all earlier values
  Database
    [E14-E19] failed transactions a second, caller left, cannot connect, commit unclear, no free connection in time, other, statement or lock too slow: 0 now and in all earlier values
    [E20] most connections in use in a pod  0 of 5  usual 0 (always)
```

E1, E2 and so on are pieces of evidence. The folder has the full record behind
each one in `evidence.json`, and `run.json` says what was asked and what could
not be checked. Flags go before the service name.

## Ask for the likely cause

`nidana explain` reads a saved run, asks Claude once through
[OpenRouter](https://openrouter.ai), checks the answer in code, and prints and saves
it. It needs an API key in `OPENROUTER_API_KEY`. Set it like this, so that it does not
end up in the history of your shell or in a file:

```
read -rs OPENROUTER_API_KEY && export OPENROUTER_API_KEY   # paste the key, then Enter
go run ./cmd/nidana explain runs/20261224T164819Z-checkout
unset OPENROUTER_API_KEY                                   # when you are done
```

Give the key a spending limit at OpenRouter. This is what an answer looks like, here
with a made-up one from the tests:

```
Service: catalog
Window:  2026-12-23 16:30:00 to 2026-12-24 16:30:00 UTC (24h)
Asked:   changes, owners, metrics

Outcome: likely cause found (the model's confidence: medium)
Suspected change: [E1] CHG7, config, started 2026-12-24 15:30:00 UTC

Summary, in the model's own words, not checked
  Pages of the catalog are slow since the page size was raised.

Claims
  [E1] The change that raised the page size is still in progress.
  [E3] GET /products takes longer than ever before in this window.

What the model could not check
  Whether the database is slow.

Next check for a person, suggested by the model
  Compare the slowest queries before and after the change.

What was checked: code made sure that the evidence behind each claim exists in
this run. It did not check that the evidence supports the claim, or that the
reasoning is right. Look at the evidence before you act.

Model:  anthropic/made-up-model
Tokens: 2100 in, 340 out
Cost:   $0.00038
Saved:  runs/20261224T163000Z-catalog/explain-20261224T163000Z.json
```

- **"Nothing looks wrong" and "not clear" are answers too,** and as good as a cause.
- **"Asked" lists the collectors behind the run,** and marks any that `COULD NOT
  ANSWER`. "Nothing looks wrong" covers only those, and the output says so. Nobody
  looked at what a collector that is not in the list would have found.
- **The model is `anthropic/claude-haiku-5.5`.** To ask another: `explain -model <name>
  <run folder>`. A call takes at most 3 minutes and 16,000 tokens, reasoning included.
- **What is sent:** the window, every fact with its evidence ID, also the messages from
  the logs, the summary and commit of a change, the name of the team, and which
  collectors could not answer. The on-call contact and the rest of the raw records are
  not. Only providers that say they do not collect the text may answer.
- **What is saved:** the prompt, the raw answer, the checked answer, the model, tokens
  and cost, in a new file each time. A failed call is saved too, if a response came
  back. If none did, it can still have cost money: look at OpenRouter.
- **It tries again at most once,** and only if OpenRouter is busy and says to come back
  within 30 seconds.

What code does with the answer:

| If | Then |
|---|---|
| a claim cites no evidence, or an ID that is not in this run | the claim is dropped, and counted |
| no claim is left | a cause or "nothing wrong" becomes "not clear" |
| the suspected change is not a change, or no claim that is left cites it | the same |
| "nothing wrong" comes with a suspected change, a gap or an interrupted run | the same |

What the check does **not** prove:

- **That a claim is true.** It only proves that the evidence behind it exists. A claim
  can cite a real number and still misread it.
- **That the summary, the confidence and the next check are right.** They are the
  model's own words. If the outcome became "not clear", the summary is not printed.
- **That nobody misled the model.** Whoever can write a change record can write text for
  the model in it. We keep that text apart and tell the model not to obey it, which
  helps but is no guarantee.

## State and numbers

The metrics collector asks Prometheus. `make dev` starts it too, and it uses the
Prometheus at 127.0.0.1:9090, such as from `make forward-monitoring`. Without one,
the brief says that it could not check, and the rest works as usual.

The brief describes and does not judge. How to read it:

- **Now** is the last 5 minutes of the window. **Usual** is the middle one of the
  5-minute values before that, with the lowest and the highest. They go back to the
  start of the window, but at most 24 hours. With fewer than 6 of them it says
  `not enough history`.
- **A 95th percentile is two edges**, such as `2s to 4s`, because Prometheus only
  knows how many requests fell between them. `more than 10s` is above the last edge.
  With fewer than 20 requests, there is no percentile.
- **0 is only written for a real 0.** Very little is `under 0.1%`.
- **`left its earlier range (0% to 4%) between 10:20 and 10:32 UTC`** means that the
  number was between 0% and 4% before, and has stayed outside of that since some
  moment between the two times. Compare that with when a change started and finished:
  - the change finished before 10:20: it came first
  - it started after 10:32: it came later, so it did not begin this
  - anything else: nobody can tell from this which came first. That speaks neither
    for the change nor against it.
- **`first counted between 10:27:05 and 10:27:20 UTC`** is there if there were none
  at all before. It comes from the counters themselves, so it is much more exact.
  The cause can still be a little older: it takes a while until something fails.
- **`start not known`** says why: it is too recent, too faint, went in and out, has
  too few values before it, has values missing around it, or began more than 2 hours
  before the end of the window.
- **`before the change: 0%, from 3 values`** can follow if the number clearly changed.
  It is the range from before, and how many 5-minute values it comes from. Compare now
  with that. A few values are weak evidence, but they are not nothing.
- **`which includes values from after the change`** means that "usual" is no fair
  comparison: now can be inside it only because of the change. It does not say which
  side is the good one. A repair is a change too.
- **These all mean different things:**

| The brief says | Meaning |
|---|---|
| `there, but not answering` | The pod exists, but does not answer Prometheus. |
| `gone` | It has no pod now, but had one in the last 7 days. |
| `missing, because payments is not answering` | Nobody counted, so there is no number. It is not 0. |
| `no requests` | It answers, and nobody asked it anything. So there is no share of errors. |
| `could not check` | We do not know. Prometheus did not answer, has no recent data about any service, or has never seen this one. The reason is behind it. |

Known limits:

- **The first 5xx can be missed.** `rate` only sees what is added after a series
  first appears, and the shop starts one for a status at the first such answer. So
  one single 5xx can still show as 0%.
- **A fault that lasts long becomes usual.** If it began more than half of the
  window ago, the middle value is from the fault. Look at the lowest and highest too,
  or use a longer window. The start is still found, because each value is compared
  with those before it, not with "usual". So a number can be inside its usual range
  and still have left its earlier one: `usual 1% (0% to 41%); left its earlier range
  (0% to 4%) between ...`.
- **Sometimes the model gets no "usual".** If the number clearly changed, but there are
  fewer than 6 values before that, or it was more than 2 hours before the end of the
  window, the model gets `null` and the reason, and the range before the change. The
  brief still shows the numbers. If the start is known or hidden by missing values, the
  model gets both, although "usual" can have values from the fault then too.
- **A healthy service can lose its "usual" too.** In a window of 1 hour, chance alone
  looked like a clear change for 3 of 450 simulated numbers, and a run has several. It
  also happens after a repair, or if the traffic only began within the window.
- **The range before the change can have a part of the change in it,** above all if it
  comes from only 1 or 2 values. Use a longer window if you can.
- **Older runs do not have that range.** For too few values, the model then only learns
  that the number changed, and not from what. If the change began more than 2 hours
  before the end, it gets the mixed numbers and the warning.
- **Update `nidana` before the collector.** An older `nidana` refuses the numbers of a
  newer metrics collector if they have such a range.
- **The two times are about 10 to 13 minutes apart for a sudden change,** and 20 to 40
  for a slow rise. Every value is about 5 minutes, and chance makes them jump around.
  A new fault gets its times after about 6 minutes.
- **Weak faults often have no times.** A wrong time is worse than none. With 26
  requests a minute, a share of errors that goes from 0% to 10% nearly always has
  them, and one from 2% to 20% in 4 of 5 runs. From 2% to 8% there are none. More
  requests make fainter faults visible.
- **The times can be wrong,** mostly for slow and faint rises. In a simulation with
  noise, all times for sudden changes were right, and more than 99 of 100 for slow
  rises. The rarest kind, from 0% to 10% over 40 minutes, was right in 95 of 100.
- **Percentiles and connections have no times.** A percentile is only two edges, and of
  the connections we only see those at the moment of a scrape.
- **"First counted" can start with a new pod.** If the pod already had some at its
  first scrape, the first time is when its process started, as the pod says itself.
  That value can be up to 1 second too early, and we leave out the rest of the second.
  It comes from the clock of the pod's machine and the second time from that of
  Prometheus, so it is only right if the two clocks agree.
- **"First counted" is left out** if such a pod does not say when it started, or says
  something that cannot be right, or if a single one came long before the others.
- **Usual does not know the time of day.** A quiet night and a busy noon count the
  same.
- **After Prometheus starts, there are no numbers for about 4 minutes.** It must
  have collected for most of the 5 minutes, or the rates would be too low.
- **A service that does not answer at the end of the window has no numbers for now,**
  even if it did answer in the first of the 5 minutes. If it was silent for only a
  part of the 5 minutes and answers again, its numbers are less exact.
- **"Last seen" and "last answered" can be almost 2 minutes early.** We ask
  Prometheus for only one check a minute, and leave out the seconds.

## Logs

The logs collector asks the Kubernetes API what the pods of the service wrote in the
last hour of the window. Lines that say the same are one message. This one is made up:

```
Logs: the messages of each pod, in alphabetical order, times in UTC
  [E21] catalog-7d9f8b6c54-x2x9z: covers only 10:18:40 to 10:45:00
      It started then. What ran before it may have had the same messages.
      Lines: 0 error, 2 warn, 310 info
    [E22] warn: "cannot save the page", error "disk answered 507 full"
        2 times, from 10:31:07 to 10:40:52
    [E23] info: "request"
        310 times, from 10:18:44 to 10:44:58
```

How to read it:

- **`covers only` matters most.** About any other time, the log says nothing. In the
  example there can have been the same error before 10:18: the pod that ran then is
  gone, and its log with it.
- **The first time is only the first in that period.** If the period does not begin with
  the container, and the message is there within its first 5 minutes, the brief adds
  that it may have begun earlier.
- **The times are those of Kubernetes,** not those that the program wrote.
- **The alphabetical order means nothing.** It is there so that no message looks more
  important than another.
- **These all mean different things:**

| The brief says | Meaning |
|---|---|
| `Lines: 0 error, 0 warn` | We read the log, and there were none in that period. |
| `no pod at 10:45:02, when we looked` | The list of pods is always about now. If the window ended long ago, there may have been one then. |
| `it started after 10:45:00` | The pod is newer than the window, so its log cannot say anything about it. |
| `could not read its log` | There may be something in it. Nobody knows. |
| `could not check the logs` | The collector could read nothing at all. |

- **After a crash, the log of the container before is read too,** because that is where a
  Go panic is. It is marked `the container before the present one`.
- **IDs and the like are replaced** with `[id]`, `[number]`, `[time]`, `[duration]`,
  `[address]`, `[email]` or `[secret]`. Numbers of up to 3 digits stay, such as a status.

To try it with `make dev`, run `make proxy-logs` in another terminal. It lets the
collector read the logs of the shop in the cluster, through `kubectl proxy` at
127.0.0.1:8001. The proxy has all your own rights, so it refuses everything except
reading the list of the shop's pods and their logs. Any program on your machine can use
it while it runs. The logs of `make dev-shop` are not in Kubernetes, so the collector
cannot see those.

**Access.** In the cluster, the collector has an account of its own, which may list the
pods in `shop` and read their logs, and nothing else. Kubernetes cannot limit that to
some pods, so the account could read the log of Postgres too. The collector does not: it
only reads the container that has the name of the service. None of our other programs has
any access to Kubernetes.

Limits:

- **Only what Kubernetes still has.** The log of a pod that was replaced is gone, and of
  the containers before the present one, only the last has a log. A log file is replaced
  at about 10 MiB. We notice that from the oldest line that is left, unless the new file
  is still empty.
- **At most an hour, 12 MiB for each log and 8 seconds for all.** If that is not enough,
  the newest lines are missing, because Kubernetes sends the oldest first. The brief then
  says `CUT OFF`, and the period ends at the last line we read.
- **At most 20 logs, 40 messages for each and about 80 in all.** With more than two
  logs, each gets fewer. Errors, warnings and lines that are not JSON are kept first, then
  the most frequent. Of more than 200 different messages in one log, only the first 200 are
  counted one by one. `LEFT OUT` says how many lines have no message in the brief.
- **Only the level, the message and the error** of a line leave the collector. All lines
  that say `request` are one message, whatever their status was.
- **Broken JSON and lines over 64 KiB are only counted,** because we cannot tell what is in
  them. Of a panic you see the first line, and the rest is only counted.
- **It cannot know everything private.** It replaces the values of fields such as
  `order_id` or `customer_name`, and what looks like an ID, an address or a password. A
  name in the middle of a message looks like any other word, and stays.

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

This runs fakesnow and the four collectors in a namespace called `nidana`, and
the shop in a namespace called `shop`. Prometheus is in `monitoring`, and the
made-up customers are in `traffic`. You need nerdctl with BuildKit, kubectl,
and a cluster whose workers are Multipass VMs called `w1` and `w2`, with a
storage class called `local-path`. There is no registry: our images are copied
to the VMs. Only Postgres and Prometheus come from Docker Hub.

```
make images              # build all eleven images, tagged with the current commit
make load                # copy them to w1 and w2
make deploy              # deploy Nidana and wait until it is ready
make shop-secret         # make up the shop's database passwords; needed only once
make deploy-shop         # the same as deploy, for the shop
make deploy-monitoring   # Prometheus, which collects the shop's metrics
make deploy-traffic      # customers, who visit the shop from then on
make forward             # reach the collectors from this machine; Ctrl+C stops
make forward-shop        # reach the shop at http://127.0.0.1:8090; Ctrl+C stops
make forward-monitoring  # reach Prometheus at http://127.0.0.1:9090; Ctrl+C stops
```

While `make forward` runs, `nidana investigate` works as above, in another
terminal. Stop `make dev` first, because both use ports 8081 to 8084. For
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
- `collector-logs` may read the shop's logs because of `logs-access.yaml`, which
  `make deploy-shop` puts there. Until then, the brief says that it has no right to.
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

## Plant a fault

The injector releases a bad version of a service in the cluster, and puts the old
one back afterwards. Like a real release, it leaves a change record in fakesnow. It
runs on your machine and uses kubectl. There are three faults, all a bad release:

| Fault | Release of | What fails | Changes |
|---|---|---|---|
| `checkout-discount` | checkout | every order for two or more items | only the release |
| `checkout-order-id` | checkout | about 32% of all orders, by chance | the release, and two harmless ones |
| `payments-limit` | payments | every order over $50, about 20% of all | the release, and a harmless one of checkout |

The cluster needs the traffic, Prometheus, and the present fakesnow and collectors. If
yours are older than this section, update them once. Do that while nothing is planted:

```
make images load deploy
```

Then plant the fault, investigate it, and revert it:

```
go run ./cmd/injector list
make fault-image FAULT=checkout-order-id       # build the bad image and copy it to w1 and w2
go run ./cmd/injector plant checkout-order-id  # takes a few minutes
go run ./cmd/injector status

make forward                                   # in another terminal
go run ./cmd/nidana investigate -window 1h checkout  # 15 minutes after planting

go run ./cmd/injector revert                   # safe to run twice
```

**Investigate 15 minutes after planting, with `-window 1h`.** By then the start times of
the numbers are known, and the harmless changes of both faults are in the window. For
`checkout-order-id`:

- Up to 5 minutes after the release, `score` refuses the run, and the later harmless
  change may not be there yet.
- From about 35 minutes on, the earlier one is no longer in a window of 1 hour, and there
  are too few values before the fault to give its start.

The harmless changes are only records in fakesnow. Nothing really changes for them. These
are the records of `checkout-order-id`:

| When | Kind | Summary |
|---|---|---|
| 25 minutes before the release | config | Raise the wait for inventory answers |
| the release | release | Make order IDs shorter |
| 4 minutes after it | config | Change the stock reservation settings for the sale |

All three are published together. The last one has a time in the future then, and the
changes collector leaves it out until that time. `revert` removes all three.

### A fault whose cause is in another service

`payments-limit` is a bad release of payments, but the orders fail in checkout. Plant it
in the same way, and investigate **checkout**, as someone with that alert would:

```
make fault-image FAULT=payments-limit
go run ./cmd/injector plant payments-limit
go run ./cmd/nidana investigate -window 1h checkout  # 15 minutes after planting
```

| When | Service | Kind | Summary |
|---|---|---|---|
| 6 minutes before the release | checkout | config | Shorten the wait for payment answers |
| the release | payments | release | Refuse charges over $5,000 |

Nidana looks only at the service that you name. So it sees the harmless change, but not
the release, and cannot name the true change yet. `score` takes that into account; see
[below](#when-the-cause-is-in-another-service). It also takes a run about storefront,
where the same orders fail, and one about payments itself.

### How it works, and its limits

- `make fault-image` takes the commit that the service of the fault runs in the cluster
  and adds one patch from `internal/inject`. It works in a temporary copy, not in your
  folder. It knows the service from the files that the patch changes.
- If planting fails or you press Ctrl+C, the injector undoes what it did. If that
  fails too, it prints the commands that are left. After a crash, run `revert`.
- `revert` restores the service first. If fakesnow does not answer, it says that the
  change record could not be confirmed as gone. Run it again later to finish.
- If someone deployed another version in the meantime, such as with
  `make deploy-shop`, `revert` leaves that one alone.
- The cluster is the one in `~/.kube/nidana.conf`. To use another:
  `make fault-image KUBECONFIG_FILE=<file>` and `injector -kubeconfig <file> plant ...`.

The true causes are in `~/.nidana-truth`, one file for each incident, and they stay
there after a revert, for scoring. A fault that was not fully planted leaves none.
`active.json` in the same folder is what `revert` needs, so do not delete it.

Known limits:

- **The patch is public in this repository.** So the agent must never get access to
  the repository, or to `~/.nidana-truth`. The rights of that folder keep out other
  users, but not a program that runs as you.
- **Prometheus remembers the fault after a revert,** for up to 7 days. If the window
  of a later investigation includes it, the "highest" of the usual values can come
  from the fault, and so can the middle one if the fault lasted long.
- **The change record can stand out.** The rollout takes seconds, while the other
  changes took 5 to 50 minutes. Their times also all have the same seconds, because
  they count back from the start of fakesnow.
- **The release still differs from the harmless changes.** It is the only one of kind
  `release`, and the only one after which a pod started again. In real life, a change of
  the config often restarts pods too.
- **Only the time speaks against the later harmless change of `checkout-order-id`.** The first orders fail
  within seconds after the release, so the start of a number usually shows that the
  later change did not cause it. But that start is a range of 10 minutes or more. In
  about 1 of 6 simulated runs, 15 minutes after the release, it included both changes.
  Then only `first counted` shows the order, and that is missing if there were failures
  before.
- **The time rarely speaks against the harmless change of `payments-limit`.** In nearly
  all simulated runs, the range in which the errors began included this change too. Only
  `first counted` shows that orders still worked after it, and that is missing if
  checkout had failures before. What is left is that payments answered with a 400, which
  a shorter wait cannot cause.
- **Payments hardly shows its own fault.** It writes no log line for a 400, and its error
  share counts only answers from 500 on. A run about payments sees more refused calls,
  counted by checkout.
- **A harmless change is only harmless because we made it up.** The agent cannot look
  into the config to find that out.
- **Change numbers are used again.** After a revert, the next fault gets the same
  number. The incident ID tells them apart.
- **The time of the revert can be late.** If someone deployed another version, the
  fault ended then, but the true cause has the time when you ran `revert`.
- **Only one fault at a time,** and only from one machine.

## Score the answers

`score` asks about each saved run several times, exactly as `nidana explain` does, and
compares the checked answers with what the injector planted. The true cause is only
used to label the run and to judge the answers. It is never sent.

First see what the right answer about each run is. This needs no key and makes no call:

```
go run ./cmd/score -dry-run runs/*
```

Then set the key as in [Ask for the likely cause](#ask-for-the-likely-cause), and run it:

```
go run ./cmd/score runs/20261231T164000Z-checkout runs/20261231T102700Z-checkout
```

The report has these parts for each run, here with made-up numbers:

```
FAULTY runs: 1
  runs/20261231T164000Z-checkout
    faulty: checkout, the true change is [E1] CHG0030017 (inc-20261231T161500Z-checkout)
    right: 9 of 10 answers (95% range: 60% to 98%)
    wrong: 1, unsure: 0, calls that failed: 0
    the check overruled 0 and dropped claims in 1
    suspected changes, in 10 answers:
      [E1] CHG0030017 release, started 16:15:00: 9  <- the true one
      none: 1
```

If the fault came with harmless changes, they are in that list too, marked `(harmless)`,
so you can see which one misled the model. `2, 1 of them unsure` means that one of those
two answers was "not clear". If such a change is not in the run, although it is one of the
same service, the report says that the run is easier than it could be.

| | Faulty run | Healthy run |
|---|---|---|
| **right** | a likely cause, and it suspects the true change | nothing wrong |
| **wrong** | another change, no change, or nothing wrong | |
| **false alarm** | | a likely cause |
| **unsure** | not clear | not clear |

### When the cause is in another service

A run about checkout during `payments-limit` is scored too, although the true change is
not in its evidence. The report shows such runs apart, and never adds them to the others:

```
FAULTY runs with the cause in another service: 1
  runs/20261231T164000Z-checkout
    faulty: checkout, but the cause is in payments; the true change CHG0030018 is not in the evidence, so "right" is not possible (inc-20261231T162500Z-payments)
    right: not possible, in 10 answers
    no change named: 4, wrong: 3, unsure: 3, calls that failed: 0
```

| Verdict | Answer |
|---|---|
| **right** | it suspects the true change; only possible if that is in the evidence |
| **no change named** | a likely cause, but no change |
| **unsure** | not clear |
| **wrong** | another change, or nothing wrong |

**No change named** is neither right nor wrong: code cannot tell whether the text blames
the right service. So the report lists the summaries of these answers, for you to judge.

Only the services that the fault is known to break can be scored like this. A run about
any other one is refused.

### What the rest means

- **Faulty** means that the run ends while the fault is planted, at least 5 minutes after
  the start. **Healthy** means that its window touches no planted fault. Everything in
  between is refused, with the reason, and so is a run about which no answer could be
  right, such as a healthy one with a gap.
- **After a revert, a window of 24 hours is refused for 24 hours,** because it still
  includes the fault. Make healthy runs before you plant, or use a shorter `-window`.
- **A failed call is not an answer.** It is counted and listed apart.
- **Every wrong answer and false alarm is listed** with its summary and the model's
  confidence, the most confident first.
- **The cost** is limited by `-max-cost`, $0.25 by default. No new call starts once it is
  reached, but up to 4 calls under way can go slightly over it. A call without a cost
  counts as the most expensive one so far, or as $0.01 if none is known. After 3 of them,
  no new call starts.
- **`-n`** is the number of tries for each run, 10 by default and 50 at most, and
  **`-model`** the model to ask.
- **Ctrl+C** starts no new calls and waits for those under way. A second one cancels them.
  Both still report and save what came back.

Scores are saved in `~/.nidana-scores`, for you only, with every answer, the model, the
Git commit and a hash of the system prompt. They contain the true causes, so they cannot
be saved in the repository or beside the runs, and the agent must never get access to them.

What a score does **not** prove:

- **That it works for other faults.** There are only three so far, all a bad release, and
  they may be easy ones.
- **That it works for other incidents of the same fault.** Ten tries on one run are not
  ten incidents. The 95% range only says how much the answers about that run vary by
  chance. A total over several runs has no range for the same reason.
- **That the reasoning is right.** Naming the true change is enough. With few changes in
  the window, a guess can hit it too.
- **That a healthy run was healthy.** We only know that we planted nothing. A fault whose
  planting failed or crashed leaves no true cause, so a run made during it looks healthy.
- **That two scores can be compared,** unless the runs, the model and the number of tries
  are the same. Look at the prompt's hash and at whether there were uncommitted changes.

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
