# Failing a protection group over

[한국어](dr-failover.ko.md)

This page is for the night a whole protection group has to come up somewhere else: a server lost, or a site lost. Read it before you are on call. [Switching to the recovery site](disaster-switch.md) is the one-server version and the two pages share their vocabulary; this one is the group version, with the declaration, the order, the traffic and the record.

**Read this first.** There is one rule this product will not let you round, and one sentence it will not let you skip.

> **Never two writers.** Nothing on the recovery side is promoted, given a service address or given traffic until every server that could still be writing this group's data has been stopped from writing: its services held down and proven on the host, its power cut and read back off, or two people have each put their name to it being off. A power cut rests on [the controller's word](#6-follow-it), and every record says so. This is enforced in four places — when a procedure is saved, when a run starts, inside the engine as each step begins against the run's own record, and at that same moment against this server's own records of whose data it is. An edited, copied or hand-written runbook meets the same refusal, and so does a one-off operation or a batch. A person who chooses to carry on past an unproven fence may advance the run and still cannot unlock a write.

> **A group's data is written only through that group's failover.** Before a promote, an address move or a traffic switch, the server works out from its own records which protection group the cluster, the address or the traffic belongs to, and who else could still be writing it. If it belongs to a group, it may only be written by that group's own failover, failback or planned switch, under a declaration somebody made and a second person approved — a procedure that reached the same end by another road would be a recovery with nobody's name on it. If the records cannot say whose data it is, the write is refused and the refusal says what would make it answerable. See [the rule in full](#whose-data-is-this).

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
| Put on the plan, before you approve it, that nobody is told | Tell anybody it is happening. **No step sends a message** |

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

### Nought behind is not the same as nothing lost

Every figure on this page is read from the recovery side, and the recovery side can only answer for what it received. With **asynchronous** replication a commit the primary already told a client about need never have left that host. Nothing on the recovery side can see such a commit: the standby has replayed everything it received, so every figure reads nought, and a write somebody was told was safe is gone.

That is not a theory. On a real pair, with the old primary alive and reporting throughout, a planned switch passed `standby.position` at nought behind and lost exactly one acknowledged write.

So this product reads one more thing: the host holding the primary says whether a commit it acknowledges **waits** for this standby, and the answer rides beside the figure as `synchronous`, with `syncReason` where nothing says.

- Where the primary waited, nought outstanding is nothing lost, and a procedure that allows nothing to be lost goes ahead.
- Where it did not wait, or where nothing says -- including every real failover, because the old primary is gone -- a procedure that allows **nothing** to be lost stops and asks a person. It costs a planned switch nothing to stop, because nobody is waiting on an outage.
- A procedure held to an ordinary recovery point objective is not held to this. A group with a five minute objective accepted that loss when it set the figure, and almost every pair in the field is asynchronous: a failover must not stop for it.

The answer is the primary's view of **every** standby it has. Nothing in either reading matches one replica row to one host -- `application_name` is whatever somebody put in `primary_conninfo`, and a client address is a route and not an identity -- so this product says yes only where every standby the primary has is synchronous. Where some are and some are not, it says it cannot tell which one this is.

**A standby whose receiver has not started places nothing.** Just after a standby's agent starts, recovery is replaying the WAL already on its disk and the receiver has written nothing, so the replay position runs ahead of the received one. The agent reports the difference as it stands rather than inventing a floor. Those two positions cannot be compared, so nothing here places a distance -- and the step says how old its reading is, because a failover declared just after a reporting round is judged on a reading two minutes old.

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
| Cut the power | Where a controller is recorded | Reported off twice by its controller, or stopped to ask. Read the word |
| Two people say it is off | The last way, when neither of the above settled it | Attested. Not proven — two people's word settles the fence, and nothing can turn it into proof |
| Read how far behind | The final position check | Nothing changed |
| **Promote** | **The recovery side accepts writes** | **No simple way back from here** |
| Start services | In the order you wrote down | Running on the recovery side |
| Add the address | Where exactly one is declared | Answering, though caches may still hold the old one |
| Move the traffic | DNS and webhook | Sent. Whether customers moved is often not yet known |
| Prove the service | Asked from outside every host | On the record |

The root caveat and the rule at the top of this page do not contradict each other. The hold is what stops systemd; what stops the *promote* is the run's own record of which fences settled, which the engine checks as each step begins. Somebody with root on the old host can start a service there, and the recovery side still will not be promoted, given the address or given traffic — because nothing on this side asks the old host what state it is in.

**A step whose outcome is unknown stops and asks.** Unknown never means fine and never means down. When the run hands over, read what the step actually said before you choose.

**If KloudView itself restarts in the middle of one.** The run is in PostgreSQL and survives: the declaration, the approval, every step's outcome and the record are all still there when the server comes back, and the run carries on from where it was. Two things do not survive.

Sessions are held in memory and are gone, so **everybody who was signed in is signed out**, including whoever is about to answer a step. They sign in again. That is a few seconds at a bad moment rather than a loss, and it is worth knowing before it happens rather than during.

And a step that was dispatched but whose outcome had not been written reads, afterwards, `the record of this step is gone and whether it ran cannot be established`. That is not a failure to find out -- it is the honest answer, and it is the one case where a step that may have taken effect and a step that never ran look identical from here. Measured, with the server killed during a promote and restarted: the step read exactly that, and the host had in fact not been promoted -- still in recovery, still on its old timeline, both sides byte-identical. The product declined to claim either way, and the state it declined to describe was the safe one. Read the host before you answer such a step; nothing on this side can answer it for you.

**A power cut in progress is the same.** The request is written to PostgreSQL before it goes to the controller, and its outcome after. If KloudView stops in between, the step comes back `unknown`, the attempt says the request went out and the controller may have carried it out, and **nothing sends it again**: by then somebody may have switched the server back on. Read the power state, then answer the step or have two people settle it. If the database is what failed, a cut that cannot be written down first is not sent at all, and a proof that cannot be written down is not a proof.

The record of that run says the same thing where a reader looks first. Its timing block reads `(not known -- the step was sent and never answered; read the host)` against the moment, not `(never)`: a record that has not established whether the promote happened must not print the one word that tells an examiner it did not.

**Write down why, because the record keeps your words and not its own.** Carrying on past a step is one answer to two different situations -- you checked the host and the step had taken effect, or it had not and you want the run to go on anyway -- and this product cannot tell which you meant. So it records neither. It records that you let the run go past that step, and then it quotes you: on the step, on the screen, and in the downloaded record. The question anybody reading a switchover afterwards asks first is why a step was overridden, and you are the only one who can answer it.

**What "proven" proves, and what it does not.** A proven fence has two inputs and neither of them is the host. One is the management controller's own word that the power is off, read back twice, from a controller whose identity matched what that host had reported. The other is this server's loss of contact with the host's agent, for at least as long as this product calls a node offline -- which is there to catch a controller that shares its server's power supply and went quiet with it.

**A proven fence stops counting when the server is heard from again.** Before each step that lets the other side write, KloudView checks whether the fenced server's agent has reported since the fence. If it has, the step is refused. After a KloudView restart it first listens for as long as the fence did. A server two people attested is not held to this, because one cut off from its clients may still report.

The cut itself is always sent, including when the controller says the power is already off. It did not used to be: a controller reporting off was taken at its word, nothing was sent, and the reading taken *before* that non-request counted as the first of the two taken after it. A controller reporting off about a machine that was running therefore produced a proven fence with no action taken against the host at all -- measured live, with the standby promoted on the strength of it. A `ForceOff` to a machine that is genuinely off changes nothing, which is why sending it costs nothing; to a machine the controller is wrong about, it does the one thing a fence is for.

That fault took **both** inputs failing at once, and it is worth stating as a conjunction. The silence leg is a hard condition, not a tie-breaker: a host that is alive and still reporting contradicts the controller outright, and the fence reads "this server is still reporting, while the controller says the power is off. The two disagree, so neither is believed." So a lying controller on its own does not get past a fence. What got past was a controller misreporting off **and** an independent cause of the host going quiet -- a stopped agent, in the measured case. Both have to hold together, which is rarer than a lying controller, and is the shape of a site hit by a network fault.

Read the two inputs together and the limit is plain. Nothing checks the machine. If a controller answers for a machine it is not attached to, answers from a stale cache, or is wired to the wrong server, the first input is false. And the second input -- silence -- is what a network failure produces first: a cut uplink, a dead agent, a full disk and a crashed process all produce exactly the silence a power cut produces. **So the strongest settlement in this product is at its weakest in the scenario it exists for.**

Measured, against a controller that accepted the request to cut the power, discarded it without acting on it, and reported the power off anyway. All three of the legs that face the controller were satisfied -- it was proven to belong to the host, it took the request, it reported off twice -- and the fourth was satisfied because the host's agent had stopped. The fence read **proven**. Throughout the window either side of that verdict the old primary's link was up, it held the service address, ARP for that address resolved to its own card, and its database was alive and answering queries. The promote then ran and there were two primaries.

What kept clients off the second one was not the fence. It was the agent on the destination host, which probes for a service address before it adds one, finding the old host still answering for it and refusing the move -- several steps after the promote, and citing the same hardware address the fence proof had cited. That probe is the only step in a generated procedure that asks the network anything about the host the run was supposed to have stopped. The service check at the end does not cover it, and says so in its own evidence every time it runs: it reports that another server may be answering the same way at another address and that this check cannot see it. The plan gap and the step's own words agree. **A group whose clients are moved by anything an agent cannot probe -- a name, a load balancer, a firewall rule -- has nothing in that position at all**, and the plan page now says so where it writes no address move.

So: check each controller against its host before the day, which the readiness page asks for, and read a proven fence as "the controller says so, and we have stopped hearing from the host" rather than "the machine is dead". Two people's word is weaker evidence of the same thing and this product never dresses it up as proof. A controller's word is stronger evidence of the same thing, and it is still one device's word about itself.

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
3. **Read the failback plan** (`?kind=failback`) and declare the way home: `event` of `come-home`, which is the one event that authorises a failback and the only thing it authorises. It is the same road the other way: the side the group is on now is fenced, the original side is promoted. It needs the same two people as the way out, and it needs them for a better reason -- by now the sides have swapped, the data to be careful of is what was written since the switch, and the host to be stopped is the one serving customers, so the first approval was given against a picture that no longer holds.
4. **Say where the copy is now.** The group's source names the node its data replicates onto, and after the rebuild that is the old primary. Nothing moves it for you: until somebody says so on the group's screen, the failback plan reports that nothing replicates onto the side the group would come up on, and refuses.

**What the loss figure says on the way home.** It is read from the copy on the original side, against the side being left. A standby somebody has just rebuilt has replayed everything it received long before it has received everything, and on its own it reads as nought behind. So the side being left is asked how much its standby has not stored yet:

- Nothing missing on either side reads as `0`. What is written after that reading and before the fence is not in it.
- Something missing reads as how long the copy has been without it, counted to the later of the two readings, and never less than one second.
- Anything else reads as **not known**, with the reason: the side being left does not report itself as the one primary, it shows no connected standby yet, either side has not been read for four minutes, or its monitoring account may not read the position. Most of these clear within one reporting round of two minutes.

Wait for the figure before you declare. The same reading is on the plan, the declaration, the position step and the record.

A **planned switch** (`?kind=planned-switch`) is the same procedure with one difference that matters: the position check is held to zero. It loses nothing or it stops.

## The drill

A failover drill is a real switch and back, declared as a drill and approved by a second person. It is not a simulation of one: there is nothing in this product that simulates a failover, and nothing here that is kinder to a drill than to a real declaration. Same declaration, same approval by a second person, same fence with the same three settlements, same refusals, same record. `drill: true` on the declaration, and the word `DRILL` on every screen, every alert and every record it writes, from the one function that decides it.

**Where the word is, and where it is not.** One function decides either word, and the console never writes `DRILL` or `REAL` itself: it renders what the server sent, so a screen cannot disagree with a record. A plan read before anybody has declared anything says `NOT DECLARED` rather than either word, because nobody has said either yet: marking a drill changes neither the procedure nor its fingerprint, so a by-hand copy printed in advance stays a valid copy afterwards, and it used to be headed REAL -- which is how somebody could carry that sheet through a drill every screen was calling DRILL. Otherwise the word is on the declaration, on the plan and in the name of the plan's downloaded file, on the readiness alert's name and summary, in the audit entry, and on the record and the name of its file. It is **not** on the hosts: an agent carrying out a drill is sent exactly the operations a real failover sends, with nothing on them to say which it is, so the journal of a fenced host says only that its unit stopped. Anybody who finds a host stopped during a drill learns it was a drill from this product, not from the host. The contract does carry `drill.start`, `drill.status` and `drill.release`, and they are **a different drill**: they belong to the [restore drill](dr-readiness.md), which restores a copy onto a worker and reads it, and no generated failover procedure emits one. A failover drill and a restore drill share a word and nothing else. And a procedure's own `notify` step sends nothing at all -- it checks that the routes exist and tells nobody, which its evidence now says -- so for that step there is no message for the word to be on. The alerts this product really does deliver carry it.

**What the approver is told, before they approve.** Two sentences a real declaration does not carry, and they are the two that should make somebody stop:

- **The interruption is real.** A drill of a failover is a failover. The service stops on the side it runs on now, on the hosts it really runs on, in front of whoever is using it, for as long as the switch takes.
- **What is written at the recovery site has to come back, and nothing here brings it back by itself.** The way home is a second run, and nobody can start it until somebody rebuilds the old side as a standby from the side that took over, by hand (see [Going home](#going-home)). Until that is done and the failback has finished, every write the drill accepts is only at the recovery site.

They are sent by the server, in both languages, so that no screen can leave one out or soften one.

**An alert raised during a drill says so in its title.** A drill really does move the group's evidence, so the readiness job really does raise "this group cannot be recovered" — at whatever hour the drill was approved for, to whoever is on call. The marking goes in the title because a title is what gets read in passing, and an on-call engineer who starts a real incident response to a drill has been failed by this product rather than by their own judgement.

**A reminder may propose a drill. Nothing starts one.** A group past its year raises a readiness finding, the finding moves the verdict, and the verdict raises an alert that says to declare one. None of that declares anything: there is exactly one call in this whole server that creates a declaration, it is the route a person calls, it runs on that request's own context, and a test holds that shape. A product that could fail a bank's ledger over on a timer would do it while everybody who could stop it was asleep.

**A drill stops and asks a person about the service address.** The old host is alive through the whole of a drill, so it is still answering for the service address when the recovery side comes to take it. The actuator on the recovery side probes for the address first and refuses to add a second holder, which is the thing standing between this product and two hosts on one address. No step takes the address off the old host: this product removes only what the same run added, so that no procedure it writes can take away an address or a hold somebody placed by hand. The plan says so before the drill starts, as `address-held-on-the-old-side` on the host that holds it. Whoever is running the drill takes the address off that host and chooses to send the move again, and the run records that they did. The same is true of a planned switch and of a failback. On a real disaster the old host's power is off and the address went with it, which is why this is a drill's problem and not a recovery's.

**What the drill feeds.** Its record is read by the readiness page next to the restore drill: when it was, what it came to, the recovery time from the declaration to the service being confirmed normal as 행정안전부고시 제18조제4항 defines it, the recovery point from what the position check actually read, which servers were proven off and which were attested, and whether the way home succeeded. A real failover counts as one: 전자금융감독규정 제23조제10항 asks for a 재해복구전환훈련, and a bank that really switched to its recovery centre has done the thing a drill rehearses. See [the readiness page](dr-readiness.md#whether-it-has-ever-been-switched-over).

## The record

`GET /api/v1/runbook-runs/{id}/failover-record`, and the same with `.txt` for the download. In the console, *Report* on the run opens it as a document and saves it in Korean or English as one file that prints with no network.

It is held to the target the group had when the run was created, not to the one it has today. It says which parts of a recovery were rehearsed and which were not, and when the next drill falls due. A run from before that copy was kept is held to the group's current figures, and says so.

### How the time is measured

행정기관 및 공공기관 정보시스템 안정성 고시 제18조제4항:

> 재해복구시스템의 복구시간목표(RTO, Recovery Time Objective)는 재해 선포한 시점부터 재해복구시스템을 가동한 후 핵심 기능이 정상임을 확인한 시점까지로 한다.

The recovery time runs **from the declaration to the service being confirmed normal**. Not from the outage, and not to the promote. That is why the declaration carries a timestamp of its own and why the last step asks the service from outside: they are the two ends of the measurement. A record missing either end says which one it has not got, rather than reporting a figure from one. The commonest reason for a missing end is a side with no service check: the run then has no step that asks, and the record says nobody asked. **Write checks for both sides.** A failback asks the original side, not the one it is leaving.

**That 고시 binds 중앙행정기관등 — government bodies, their affiliates, local authorities and public institutions (제2조제1호). A commercial bank is not one of them.** For a group on the finance profile the clause is quoted as the *definition* of how a recovery time is measured, not as the rule that binds the group, and the record says exactly that where it quotes it. It is quoted for both kinds of group because it is the only clause in either document that fixes where the measurement starts and stops, and a figure measured between two unstated points is not a figure.

### What the time is held against

Two different things, reported separately.

**The objective the group's operator wrote down.** A promise somebody made. The record says whether it was met.

**The ceiling the group's own regulation puts on it**, read from its criteria profile. For a financial institution that is 전자금융감독규정 제23조제9항:

> ⑨ … 이 경우 핵심업무의 복구목표시간은 3시간 이내로 하되, 「보험업법」에 의한 보험회사의 핵심업무의 경우에는 24시간 이내로 한다.

Three hours for a core business function, 24 hours for an insurer. For a public-sector group it is the per-tier figure in 별표 10. The record reports whether the measured time came inside that ceiling **and**, separately, whether the objective the operator wrote down is itself inside it — because an operator who recorded five hours for a core business function has recorded a number the regulation does not allow, and a record that said "within RTO" against it with nothing beside it would be helping somebody fail an examination.

Where the profile names no figure, the record says so rather than treating the operator's own number as the rule.

### What else is on it

Who declared and who approved, in their own words, and plainly when those are one account; which servers could have been writing and how each was stopped, keeping proven and attested apart; the loss read at the promote, against the group's recovery point; every step with how long it took, and how long it then waited for somebody to answer it, which is counted apart from the step's own time; how many times it had to be sent where a person looked at the host and asked for it again; what each person who answered a step actually wrote, in their own words and under their own name; and what the record cannot say — which is never an empty list.

A real failover is **not** reported as the year's exercise. 전자금융감독규정 제23조제10항 and 제24조제1항, and 행정안전부고시 제20조, oblige a yearly drill; an exercise is something chosen and planned, and a disaster is neither. A finished drill counts; a real disaster does not, and the record says why.

## KloudView on the lost site

If this server runs at the group's primary site, a disaster that takes that site takes KloudView with it, and none of the procedure above can be run from here. This product does not solve that. What it does is:

- say so, as a gap on the plan page, when it knows which site it is at;
- give you the whole procedure as numbered instructions you can follow with nothing installed.

Running a second KloudView at the recovery site, with the credential directory copied there, is the other half and is a decision for you.

## Whose data is this

The rule above is held in four places. The first three read the procedure and the run; the fourth reads this server's own records, because a procedure and a run both say whatever their author wanted them to say. A hand-written procedure can fence a server that has nothing to do with a group and then promote that group's standby while the group's primary is up and taking writes on another host. Read as a procedure and read as a run, nothing about it is wrong.

So before any step that would let a host write, the server works out two things for itself.

**Whose data it is.** A promote names a cluster, and a protection group declares a replicated source by that name. An address move names an address, and the hosts that may hold it declare it to their own privileged helper. A traffic switch names the group outright. A start names a unit, and a group's members are units on nodes.

| What it reads | Where it comes from |
| --- | --- |
| The cluster's group | the group's protection sources, by source name |
| The address's group | the groups of the hosts whose declaration names an address of that name |
| The traffic's group | the run's own group, which a traffic switch cannot be without |
| The unit's group | the group's member list |

**Who else could still be writing it.** For a cluster: every other host the group declares a copy of it on, and every host in the fleet whose own database reading says it holds a primary of that exact cluster identity — including a host in no group at all. For an address: every other host whose declaration names an address of that name, because an address is a thing exactly one host may answer for. That is asked of the whole fleet, hosts in no group included. For a unit: every other host of its group that reports holding a primary of that group's data.

Then:

1. **Two groups naming one thing is refused**, and the refusal names both. That is how you find out your two groups are describing one cluster.
2. **Data in a group is written only through that group's own failover, failback or planned switch**, under a declaration somebody made and a second person approved. This applies to the promote, the address and the traffic switch — the three steps a failover is made of.
3. **Every server the records say could still be writing has to have settled in this run**, however it was settled, whatever the run itself says about which servers those are.
4. **Records that cannot say are a refusal, not a pass.** A cluster no group declares and no host reports cannot be placed, so promoting it is refused; the refusal says to put the cluster in a protection group on both hosts. An address no host declares cannot be placed either; the refusal says the hosts have to declare it first. Unknown is not "nobody": a product that cannot see who writes a bank's ledger must not be the one to say nothing does.

### A host that is gone and still declares the address

The last thing a host said about its addresses is kept after the host is gone, so a server scrapped last year can still stand in the way of an address move. Its silence does not free the address, however long it lasts: a host with a dead agent may still be answering for it. Two things do:

- **Somebody removes the host from KloudView** (*Agent Fleet*, which needs `agents:delete`). Its declaration stops counting at once. A host a protection group names cannot be removed until it is taken out of the group. If the host enrols again, it counts again.
- **Two people record in the run that the server is off or cut off** (`POST /runbook-runs/{id}/fence-attestations`, with that host as `nodeId`), and the address step is sent again. This is for the night itself. Their word stands for 30 minutes in that run only, and stops counting if the host reports after either of them gave it.

This settles an address and nothing else. A host that reports holding the primary still has to be stopped by the run. The host taking the address also probes the network for it first, and refuses where anything answers.

### Starting and restarting a service

A start is not one of the three. Holding every start of a group's unit behind a declaration would refuse the ordinary service recovery that most of this product is for, so a start is held to rule 3 alone and not to rule 2.

What that means in practice: **a group's unit is started only where no other host is reported holding a primary of that group's data.** Restarting the group's database on the side that holds the primary is service recovery and goes straight through. Starting it on the side that does not is a second writer — a PostgreSQL unit whose data directory holds no standby signal comes up as a primary, and an application unit starts writing the moment its own scheduled jobs do — and is refused until the host that holds the primary has been stopped. After a failover the two sides have swapped, and so has the answer: the start that was allowed yesterday is refused today, from the same records, with no bookkeeping about sides at all.

**A host that has gone quiet is not a host that has stopped writing.** Where no other host in the group is *reported* holding the primary and one of the group's hosts has sent no recovery evidence at all, the records cannot place this data, so rule 4 applies and the start is refused until that host has been stopped in this run. Its agent being down is not evidence that its database is. The one case this does not catch is the one it must not: a restart on the host whose own evidence says it holds the primary goes straight through, whatever any sibling is or is not saying, because that is service recovery and a quiet agent elsewhere in the group must not refuse it.

A unit no protection group names is one host's own service. Nothing here is about it.

### Whose live primary would this stop

The rules above keep a second server from writing. This one keeps the first from being stopped. A hand-written procedure, a run of another group, a one-off operation, a batch or a power cut asked for directly could each hold down or switch off the host a group is being served from, or take its service address away, and that is an outage of the group with nobody's name on it.

So before a `service.fence`, a `vip.remove` or a power cut, the server works out from its own records which groups name the host, and where each group's live primary is.

1. **A host no group names is left alone**, whatever state the records are in.
2. **The group's own declared run is left alone.** Its failover, failback or planned switch stops its own hosts.
3. **Anything else is refused on the host that holds the live primary**, for every service on that host and not only the ones the group names. Nothing in the records ties a unit to a cluster, so a database unit nobody put in the group looks like any other.
4. **Records that cannot place the primary refuse it on every host of the group.** That is: the records cannot be read, no host has reported holding the primary since the group last moved, two hosts both report it, or the group's own run is under way. The host nobody has heard from may be the one serving. A host that reports being a standby may be stopped, and so may any host while another one reports holding the primary.
5. **An old primary may be stopped.** A promote starts a new timeline. Where two hosts report one cluster as a primary, the one on the earlier timeline is the old one.

Restarting and starting a service are not stops. Service recovery is not held to any of this.

**Two groups on one host.** Each group's own run may hold its own services down there. Cutting the power would take the other group with it, so that step is refused and the run asks a person: hold the services down, switch the other group over first, or have two people settle it.

**The service address.** Taking an address off is held to the same rules as holding a service down. No generated procedure takes one off, so while the group's own run is waiting for the old host to let go of the address, take it off on that host.

**When it cannot wait.** Switch the server off at the rack, at the power strip or on its controller's own screen. That needs nothing from KloudView. Then declare, and have two people record what they saw in the group's run.

| Where it is read | What a refusal looks like |
| --- | --- |
| A run being asked for, and its dry run | `409 run_refused`, limit `live_primary_stop` |
| Somebody approving a run | `409 stop_refused` |
| Each step as it begins, and an undo before it is sent | The step rests `unknown` or the run asks a person. Nothing is sent |
| A one-off operation or a batch, asked for and approved | `409 stop_refused` |
| A host taking an operation that was approved earlier | The operation ends `failed`, with the reason |
| `POST /power-controllers/{nodeId}/fence` | `409` with a `refused` attempt, which is kept and audited |

### One-off operations and batches

`POST /api/v1/operations` and `POST /api/v1/operation-batches` carry no fence, no declaration and no record of what settled, so there is nothing to hold them to. They are held to the same derivation and refused with `409 write_refused` when it places a **promote, an address move or a traffic switch** in a protection group, or when it names another host that could be writing. What is left through is the case the records can answer safely: data in no group that nothing else could be writing — an address on a standalone host, for instance.

A **start or a restart is not held to the declaration here either**, for the reason it is not held to it inside a run: restarting a group's database on the host that holds its primary is service recovery, and it is the commonest thing anybody does with this route. It is held to the writers alone — the same rule — so a start on the side that does not hold the primary is still refused.

If you find yourself wanting a one-off promote, what you want is the group's failover. It is one request and it carries the declaration, the approval, the fence and the record.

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
