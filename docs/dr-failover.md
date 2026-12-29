# Failing a protection group over

[한국어](dr-failover.ko.md)

This page is for the night a whole protection group has to come up somewhere else: a server lost, or a site lost. Read it before you are on call. [Switching to the recovery site](disaster-switch.md) is the one-server version and the two pages share their vocabulary; this one is the group version, with the declaration, the order, the traffic and the record.

**Read this first.** There is one rule this product will not let you round, and one sentence it will not let you skip.

> **Never two writers.** Nothing on the recovery side is promoted, given a service address or given traffic until every server that could still be writing this group's data has been stopped from writing: its services held down and proven on the host, its power cut and read back off, or two people have each put their name to it being off. This is enforced when a procedure is saved, again when a run starts, and once more inside the engine as each step begins — against the run's own record, not against the procedure. An edited, copied or hand-written runbook meets the same refusal. A person who chooses to carry on past an unproven fence may advance the run and still cannot unlock a write.

> **Say what is lost.** Nobody approves a failover without being shown how much recent data may be lost, or being told that it cannot be known. The approval carries the figure back, and an approval that does not match what the page showed is refused.

Everything else on this page follows from those two.

## What the product does, and what it does not

| It does | It does not |
| --- | --- |
| Generate the whole procedure from the group | Decide that a disaster has happened |
| Refuse a group it cannot fence, and say why | Promote a MySQL or MariaDB replica |
| Hold every write behind a settled fence | Rebuild an old primary as a standby |
| Read how far behind the copy is, and stop if it is too far | Demote anything, ever |
| Fence, promote, start in order, move the address and the traffic | Say whether every customer reached the recovery side |
| Ask the service from outside whether it answers | Switch a fenced server back on |
| Measure the recovery against the group's objectives | Know whether the recovery side can carry the real load |

## Before the day

Everything in this section is read by the dry run, and anything missing shows up there as a gap with the one thing to do about it. Open `GET /api/v1/protection-groups/{id}/failover-plan` on a quiet afternoon and close the gaps then. `kind` defaults to `failover`, so that call and `?kind=failover` on the night return the same thing.

1. **Two sites, and every member node in one of them.** A node in neither is refused: a failover that guessed which side a node was on could fence the wrong one.
2. **Members with a start order.** The recovery side starts in that order; the losing side is stopped in the reverse of it, so what needs the database goes down before the database.
3. **The actuator on every node, with its declaration.** `/etc/kloudview/actions.json` has to name each member service with `fence` and `start`, and the standby's cluster with its system identifier. See [the actuator](actuator.md). Run `/usr/local/lib/kloudview/kloudview-actuator actuator check` on each host and read what it prints; the server reads the same answer through the agent.
4. **A management controller per node on the losing side, proven.** A controller nobody has checked is not a fence anybody can rely on at night. See [switching to the recovery site](disaster-switch.md#before-the-day).
5. **At least two people holding `power-fencing:attest`.** Two people's word is the last way a fence settles, and it is the only one that works when a site is gone with its controllers in it.
6. **People on the group's declarer list who will answer the phone.** Whoever holds `protection-groups:declare-authority` sets the list, and nobody can add themselves.
7. **Exactly one service address declared on the host that will carry the group**, if its clients reach it by one. A host declaring two gets no address step, because an address this product guessed at is an address two hosts could end up holding.
8. **Traffic settings and service checks for the recovery side**, not only for the originals. A listening socket a node reported about itself was never a service answering.
9. **Recovery objectives on the group.** Without them the record has nothing to measure against.

### A group that cannot be fenced has no failover plan

If a node on the losing side has no actuator entry that would hold its services down, no management controller whose power cut could be proven, and fewer than two people hold the attest grant, then nothing can stop it writing. The plan page says so, names which of the three is missing, and offers no procedure. That is the honest answer: a plan whose first step cannot run is worse than no plan, because somebody finds out at two in the morning.

## On the night

### 1. Make sure it is the server, and not the network

Look at another node in the same rack and on the same network. If they are silent too, the server may still be running and writing. A silent agent says only that nothing is arriving.

### 2. Read the plan

`GET /api/v1/protection-groups/{id}/failover-plan?kind=failover`

This changes nothing. It is the dry run, and it answers everything that can be answered without touching a host: whether each host's actuator allows what the plan would send, whether the standby's cluster identity has reached this server, whether it is connected and how far behind, whether the controllers are proven and their logins readable, whether anybody could declare, whether the address is declared exactly once, whether the traffic settings and the service checks exist — and what cannot be known at all.

Read the whole procedure. Every step says where the group is if the run stops there, what is safe to do next and what is not, and the step past which there is no simple way back is marked **before** it runs.

**Download the by-hand steps.** KloudView may be on the site you are about to declare lost. The download is the same procedure as numbered instructions somebody can follow with nothing installed. Keep a copy where the site's loss cannot reach it.

### 3. Declare

`POST /api/v1/protection-groups/{id}/declarations`

One person on the group's list, checked at this moment and not when the group was written. Name the event, what you saw, and why this is a disaster for this group. A declaration with no account of what was seen is a button press, and it is the first thing an examiner asks for.

The declaration pins the evidence and the expected loss as they are now, and the list of servers that will have to be fenced. It stands for **30 minutes**.

If somebody else has already declared, you get a refusal naming them. **Go and approve theirs.** That is what makes this two people.

A drill is declared through this same path with `"drill": true`, and says `DRILL` on every screen, in every message, and in every record, for ever.

### 4. Approve

`POST /api/v1/disaster-declarations/{id}/approve`

A second person — not the declarer, and the product refuses the same account under a different spelling. They say why they agree, and they name the loss they are approving in seconds, or `-1` if the page told them it could not be known. If that figure no longer matches what the evidence says, the approval is refused and they read it again.

From the approval the window shortens to **15 minutes**. Whoever approved read evidence that was new; a quarter of an hour later it is not.

Until the first host is touched, anybody who may declare can withdraw it in one request. After that there is nothing to withdraw, and the refusal says so.

### 5. Start it

`POST /api/v1/protection-groups/{id}/failover` with the declaration's id and the plan's fingerprint.

The fingerprint is the procedure you were shown. If the plan has changed since — a host's declaration arrived, a controller was proven, a standby became a primary — the start is refused and you read it again. A failover that silently ran a different procedure from the one on your screen is the one mistake this route will not make for you.

### 6. Follow it

The run is an ordinary procedure run, on the ordinary run screens. What it does, in order:

| Step | What it is | Where the group is if it stops here |
| --- | --- | --- |
| Approve | One approval covers the whole of it | Nothing touched |
| Check the evidence | The facts read again and compared with the approval | Nothing touched |
| Hold services down | On each losing node, reverse start order | Held, and systemd cannot start them. A person with root still can |
| Cut the power | Where a controller is recorded | Off and proven, or stopped to ask. Read the word |
| Two people say it is off | The last way, when neither of the above settled it | Attested. Not proven — two people's word settles the fence, and nothing can turn it into proof |
| Read how far behind | The final position check | Nothing changed |
| **Promote** | **The recovery side accepts writes** | **No simple way back from here** |
| Start services | In the order you wrote down | Running on the recovery side |
| Add the address | Where exactly one is declared | Answering, though caches may still hold the old one |
| Move the traffic | DNS and webhook | Sent. Whether customers moved is often not yet known |
| Prove the service | Asked from outside every host | On the record |

The root caveat and the rule at the top of this page do not contradict each other. The hold is what stops systemd; what stops the *promote* is the run's own record of which fences settled, which the engine checks as each step begins. Somebody with root on the old host can start a service there, and the recovery side still will not be promoted, given the address or given traffic — because nothing on this side asks the old host what state it is in.

**A step whose outcome is unknown stops and asks.** Unknown never means fine and never means down. When the run hands over, read what the step actually said before you choose.

**After the promote there is no undo.** The way home is a failback, which is a different procedure with its own data loss. This product has no demote and never will: demoting a cluster that has accepted writes is not an undo of a promote, it is a second decision.

### 7. The old server coming back

A server that was fenced and is switched on again comes back believing it is still in charge. Before it is ever powered on:

- Its member services are still held down by the actuator's two holds, and a reboot does not lift them. That is the point of the hold. **Do not unfence them** until you have decided this server is not a writer.
- Check its own network configuration for the service address. A reboot puts back an address that lives in a config file, and an address two hosts both claim is a split brain waiting for a reboot.
- Check its scheduled jobs and timers. A nightly job on the old primary writes to the old primary.

Switching a fenced server on needs its own grant, `power-fencing:power-on`, separate from the one that cut it.

## Going home

A failback is **not a rewind**. The side the group is on now is the primary, and the old primary has whatever it held and never sent — which is the only remaining record of what the failover cost.

1. **Have a DBA rebuild the old primary as a standby of the new one.** `pg_rewind` or a fresh base backup. Both throw that data away, so keep a copy of its data directory first. **KloudView does not do this**, deliberately: the one command that would make a failback automatic is the command that destroys the evidence of what the failover cost, and a product that ran it would be deciding on its own that nobody needs to look at the old primary again.
2. **Let it catch up.** The plan refuses a failback onto a cluster that is not a connected standby, and says so.
3. **Read the failback plan** (`?kind=failback`) and declare it. It is the same road the other way: the side the group is on now is fenced, the original side is promoted.

A **planned switch** (`?kind=planned-switch`) is the same procedure with one difference that matters: the position check is held to zero. It loses nothing or it stops.

## The record

`GET /api/v1/runbook-runs/{id}/failover-record`, and the same with `.txt` for the download.

### How the time is measured

행정기관 및 공공기관 정보시스템 안정성 고시 제18조제4항:

> 재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 재해복구시스템을 가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다.

The recovery time runs **from the declaration to the service being confirmed normal**. Not from the outage, and not to the promote. That is why the declaration carries a timestamp of its own and why the last step asks the service from outside: they are the two ends of the measurement. A record missing either end says which one it has not got, rather than reporting a figure from one.

**That 고시 binds 중앙행정기관등 — government bodies, their affiliates, local authorities and public institutions (제2조제1호). A commercial bank is not one of them.** For a group on the finance profile the clause is quoted as the *definition* of how a recovery time is measured, not as the rule that binds the group, and the record says exactly that where it quotes it. It is quoted for both kinds of group because it is the only clause in either document that fixes where the measurement starts and stops, and a figure measured between two unstated points is not a figure.

### What the time is held against

Two different things, reported separately.

**The objective the group's operator wrote down.** A promise somebody made. The record says whether it was met.

**The ceiling the group's own regulation puts on it**, read from its criteria profile. For a financial institution that is 전자금융감독규정 제23조제9항:

> ⑨ … 이 경우 핵심업무의 복구목표시간은 3시간 이내로 하되, 「보험업법」에 의한 보험회사의 핵심업무의 경우에는 24시간 이내로 한다.

Three hours for a core business function, 24 hours for an insurer. For a public-sector group it is the per-tier figure in 별표 10. The record reports whether the measured time came inside that ceiling **and**, separately, whether the objective the operator wrote down is itself inside it — because an operator who recorded five hours for a core business function has recorded a number the regulation does not allow, and a record that said "within RTO" against it with nothing beside it would be helping somebody fail an examination.

Where the profile names no figure, the record says so rather than treating the operator's own number as the rule.

### What else is on it

Who declared and who approved, in their own words, and plainly when those are one account; which servers could have been writing and how each was stopped, keeping proven and attested apart; the loss read at the promote, against the group's recovery point; every step with how long it took; and what the record cannot say — which is never an empty list.

A real failover is **not** reported as the year's exercise. 전자금융감독규정 제23조제10항 and 제24조제1항, and 행정안전부고시 제20조, oblige a yearly drill; an exercise is something chosen and planned, and a disaster is neither. A finished drill counts; a real disaster does not, and the record says why.

## KloudView on the lost site

If this server runs at the group's primary site, a disaster that takes that site takes KloudView with it, and none of the procedure above can be run from here. This product does not solve that. What it does is:

- say so, as a gap on the plan page, when it knows which site it is at;
- give you the whole procedure as numbered instructions you can follow with nothing installed.

Running a second KloudView at the recovery site, with the credential directory copied there, is the other half and is a decision for you.

## Permissions

| Grant | What it allows |
| --- | --- |
| `protection-groups:read` | Read the plan and the declarations |
| `protection-groups:declare` | Declare a disaster, and withdraw a declaration |
| `protection-groups:approve-declaration` | Be the second person |
| `protection-groups:declare-authority` | Change who may declare, a node's controller, a group's traffic settings |
| `runbook-runs:create` | Ask to start the failover, on every node it touches. Not enough on its own: the start also needs a live declaration two people have been through, and the fingerprint of the plan you were shown |
| `power-fencing:fence` | Carry out the power fence inside it |
| `power-fencing:attest` | Put your name to a server being off |
| `power-fencing:power-on` | Switch a fenced server back on |

`declare` and `approve-declaration` are two grants because the whole of that step is that one account cannot be both people. Holding one is not holding the other, and whoever holds either still has to be on the group's own list at the moment they act.
