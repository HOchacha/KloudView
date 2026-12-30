# DR readiness

For each protection group this answers one question: **if this fails now, can we recover it, and within the target?** It is a judgement, and it is made from the [recovery evidence](dr-protection.md) the agents report and from nothing else. Every verdict carries the evidence it was read from, the document that obliges it — or the statement that nothing does — and the next step.

**A false "ready" is the worst thing this product can do.** Everything below is arranged around that. A reading that could not be taken is `unknown` and never a pass. A question nobody has implemented is listed as unanswered rather than left out. And where the evidence does not say where a copy is kept, the answer is that nobody has said, never a guess in either direction: a product that guesses "fine" is the thing this exists to prevent, and one that guesses "lost" gets switched off and takes the real answers with it.

> **These five verdicts, the order they are ranked in, and the fencing rule are KloudView's own rules. They are not an official standard and are never presented as one.** The citations in the rule table say what a published document obliges its readers to do. The verdict beside them is this product's judgement about the evidence it could read, which is a different kind of statement. No document publishes these labels, nobody certifies a site against them, and nothing here should be quoted to an auditor as a standard. The console says the same thing on both screens that show a verdict.

The engine is one Go file, `apps/server/internal/domain/dr_readiness.go`, and this page is written to be read beside it. It reads nothing and writes nothing: the caller gathers the evidence, so every verdict is a function of its input and the clock it was given.

## The five verdicts

Worst first. The rank is the position in this list, counting from zero, and `WorseOf` is how an item decides an event and an event decides a group. A word this product does not define ranks worse than all of them, so a value that should not exist can never read as better than one that does.

| Rank | Verdict | On screen (English) | On screen (Korean) | What it means |
|---|---|---|---|---|
| 0 | `not-recoverable` | Not recoverable | 복구 불가 | The evidence says positively that a recovery would not work. |
| 1 | `unknown` | Cannot tell | 확인 불가 | A question could not be answered from the evidence that was readable. |
| 2 | `misses-target` | Misses the target | 목표 미달 | A recovery would work and would not meet the figure the group signed up to. |
| 3 | `needs-work` | Needs work | 보완 필요 | A recovery would work, inside the target, with something about it that should be put right. |
| 4 | `ready` | Ready | 준비됨 | Every question asked of the evidence was answered and none of them badly. |

**`unknown` ranks second worst — worse than every verdict except `not-recoverable` — and that placement is deliberate.** A bank cannot act on "we could not tell" any more than it can act on "not recoverable", and an operator who reads an unanswered question as a passed one is in exactly the position a false ready puts them in. Both are alerted at `critical`; `misses-target` and `needs-work` are alerted at `warning`.

A group the evaluation job has not reached yet is `unknown` with `status: awaiting-evaluation`, never absent and never ready.

## Three events, and the items each is judged on

A group is judged against three different questions and never one. A replica answers the first and is no part of the second.

| Event | On screen (English) | On screen (Korean) | Items judged |
|---|---|---|---|
| `server-failure` | Server failure | 서버 고장 | coverage, freshness, integrity, location, restore-test |
| `data-damage` | Data damage or deletion | 데이터 손상·삭제 | coverage, freshness, integrity, restore-test |
| `site-disaster` | Site disaster | 사이트 재해 | coverage, freshness, integrity, location, restore-test |

It is not a cross product. A copy on the same server still undoes a deletion, so `location` is no part of judging data damage.

| Item | On screen (English) | On screen (Korean) | The question |
|---|---|---|---|
| `coverage` | What is covered | 보호 범위 | Is anything declared that protects this data? |
| `freshness` | How recent | 최신성 | How far back would a recovery have to go? |
| `integrity` | Whether the copy is sound | 사본 무결성 | Is the copy sound, and does anybody know? |
| `location` | Where the copy is | 사본 위치 | Is a copy somewhere this event would not take? |
| `restore-test` | Restore test | 복구 시험 | Has a recovery of this group been rehearsed? |

**The worst item decides the event, the worst event decides the group, and everything that fired stays visible.** A group is not reduced to its worst finding: every rule that fired is on the group with its own subject, evidence and next step, filed under the item and the event it answers. An item with no findings is `ready`, because the questions are asked of the evidence and nothing to report is the evidence answering. An item whose question could not be asked at all — because the evidence it reads could not be read — is `unknown` rather than `ready`, even where no rule fired about it. An item nothing judged that shows as a pass is the same lie as a false ready, told one level down where it is harder to see.

One fact reached from two directions is reported once: a finding is keyed by event, rule code and subject.

## The restore test: when a group can be `ready`

A group reaches `ready` when every check this product makes passes, and one of those checks is now a **restore drill**: a backup of the group read back on a host, started, checked, measured and removed, with the record kept. Until a drill of this group has passed and is still current, the restore-test item is not `ready`, so neither is the group.

The reason is this product's own rule and is stated as one: a copy nobody has read back is not a copy anybody has. Evidence that copies exist, are sound, are recent and are kept elsewhere is evidence about the copies — about what a backup tool said of its own files. It is not evidence that the data comes back. Only a drill is.

**What a drill is, and what it is not.** A restore drill restores one declared backup into one declared, dedicated directory on a host, starts the database from it on a private socket, reads the point it reached out of the database itself, asks the declared questions of it, measures each stage, removes it and records all of that. It is **not** the yearly recovery switchover drill 전자금융감독규정 제23조제10항 and 제24조제1항 require, nor the 훈련 of 행정안전부고시 제20조: nothing is failed over, no address moves, no service is served from the recovery site and nobody is rehearsed. Those obligations stay open whatever a drill says, and they are now read on their own: `failover-path.*` says whether a switchover could run at all, and `failover-drill.*` says what this group's recorded switches came to and when the next one falls due. A restore drill closes neither. The console says this on every screen that shows a drill, and the server says it in the `note` of every drill route.

**What the measured time is, and is not.** The drill measures a restore: the restore stage plus the recovery stage, which is what `restore-test.slower-than-the-target` compares with the group's `rtoMinutes`. A real recovery also needs somebody to notice, decide, approve, switch traffic over and check the service, and none of that is in the number. So the rule's sentence says "the restore alone", and a drill meeting the target does not mean the recovery will.

**How current is current.** `ReadinessDrillCurrentDays` is **31 days**, and it is quoted rather than chosen: NIST SP 800-209 DP-SS-R3(b) is the only one of the documents behind this engine that names a frequency — "periodically test backups (at least monthly for critical data) ... an end-to-end test restore ... a complete recovery of the dataset to a sandbox recovery environment". NIST SP 800-53 names none anywhere (CP-9(1) and CP-9(2) are organization-defined), and RA-SS-R5 says only "periodic".

**What makes a drill stop describing the group.** `restore-test.setup-changed` fires when what the group holds now is no longer what the drill restored, in one of the three ways this engine can actually read: a different database major version, a different backup tool, or a newest copy more than four times the size of the one the drill restored. Anything else a change could be — a different repository, a re-keyed one, a schema nobody drilled — is not readable from here and is not claimed to be.

**The group's own site matters.** A drill that only ever ran beside the primary proves the copies can be read *there*. `restore-test.primary-site-only` fires on the site-disaster event alone, because that is the event where reading them at the other site is the question.

**Customer information in a test, and the question this product does not answer.**
A restore drill restores real customer data onto a host. 전자금융감독규정
제13조제1항제8호 forbids using 이용자 정보 in a test, allowing it only for a
corporate customer who has consented as the 금융감독원장 prescribes, or where the
use is unavoidable and the information is **converted** before use and deleted
the moment the test ends. A drill converts nothing — a converted copy would not
prove the backup restores — and it deletes what it restored when it finishes,
and proves it did. 제13조제1항제7호 of the same article obliges the institution to
verify its important backup data periodically, which is exactly what a drill
does, and is why `restore-test.not-recorded` cites it.

Whether a restore drill is a test under 제8호, or the verification 제7호 obliges,
or both, is a reading of the rule that binds the customer. **KloudView does not
decide it, and nothing in this product grades the answer.** What it does is make
sure the question reaches the right person before the data reaches the host:

- A run that would start a drill on a group that pinned the **finance** profile
  is **refused** until the person asking records, in their own words, on what
  basis the drill is allowed. The refusal carries the rule itself — both
  articles, both exceptions, and the sentence saying this product does not
  decide between them — because an operator told only that a field is required
  goes looking for the rule, and the point of asking is that they read it first.
- The **dry run** calls the same check, so the rule and the question are on the
  screen before anybody asks for the drill at all. The console shows the rule in
  English and in Korean, written out rather than linked.
- What was recorded is kept **verbatim** on the run, in the run's timeline, in
  the audit entry for the request, and on the drill record the host reports
  afterwards. The server takes it off the run and never off the host's report: a
  host that could set it would be writing its own permission.
- A group on any other profile is **not asked**. 전자금융감독규정 binds the
  institutions it names and nobody else, which is the rule every other citation
  in this product follows. The drill record says which case it was
  (`customerDataBasisRequired`), so a record with no basis on a group that was
  never asked reads differently from one on a group that was — the console says
  the second in words, in red.
- A drill about a group this server does not hold is **refused**. If nothing
  here can say which rules a group is held to, the answer is not to assume the
  lenient ones.

What this does **not** do: it does not make a drill lawful, it does not record a
consent, and it does not check that whoever typed the basis was entitled to
decide it. It records who asked, when, and what they said the basis was. The
one limit worth naming: a drill started on the host itself rather than through
a procedure carries no basis, because there is no run to take one from, and the
console says so rather than leaving the field looking answered.

**Less evidence never improves the answer.** `restore-test.not-recorded` is `unknown`, not `needs-work`, and that is a consequence of the monotonicity law rather than a judgement about how bad it is: `setup-changed` and `point-not-measured` are `unknown`, so if "no drill at all" were worse than them, deleting a drill record would improve a group's verdict. The property test asserts exactly this.

### When the next drill falls due

A switchover drill is counted for one year from the last one that stands as a proof, and a restore drill for 31 days from the last one that worked. A real failover is not counted, because the rule asks for a drill. The switch home is not counted either: both documents ask for a switch *to* the recovery centre, and the way home comes days or weeks later. Where a group's own document asks for no real switch, the [readiness report](api.md#reports-to-hand-over) still counts the year and says that it is this product's own rule.

### What this means for alerts

A group's alert is raised when its verdict first becomes anything but `ready`, and a notification is sent on **every later change of that verdict, improvements included** — the same alert, carrying the new severity and a summary that names the new verdict. Nothing is sent while the verdict stays where it is, however much the findings underneath it move.

**An improvement is not announced as a resolution.** The notification layer renders a resolved event into the title of every channel, so a group that merely became less bad than it was would arrive as `[CRITICAL] DR readiness: Core banking resolved` above a sentence saying its recoverability cannot be told. That is a false "ready" reached through the alert instead of the page, and it is worse than one on the page, because a title is read in passing and a page has to be opened. So `resolved` is kept for a group reaching `ready`, which a group with no passed and current drill cannot do. An operator learns a group got better by being told its verdict moved, not by being told the trouble is over.

An alert is also closed, silently and with no notification, when the group itself is deleted: a group that no longer exists is not news of a recovery that now works.

## The rule table

One Go table, `ReadinessRules`, decides every verdict, and nothing outside it decides one. A finding is a row of this table plus the subject it is about, the figures in its sentence and the evidence it was read from. A finding whose code is not in the table is a bug, and a domain test asserts every emitted code resolves.

There are **88 rules**, in three families. The *evidence* rules say whether what follows is evidence at all. The *usability* rules — `copy.*` and `replica.*` — say which copies and replicas are evidence of a recovery, and every exclusion writes its own finding naming why, which is what lets "the newest copy is corrupt" and "there is no copy" be the same question asked twice. The *item* rules then read only what is left.

The tables below are in the Go table's own order. The **event(s)** column is the rule's `Events` field, and `all` means the field is empty and the rule fires for every event. **What it means** is the rule's own `Summary`, which is the one line the docs and the console both read, quoted as the code writes it.

The **basis** column is short for the documents below. Each citation was checked line by line against the published text, several were deliberately taken back off rules where they did not carry, and nothing here is paraphrased from memory. Do not reword one.

| Short | Document |
|---|---|
| **P** | **This product's own rule.** No published document is cited. The basis carries no document, and the API sends `{"productRule": true}` for it. |
| **F** | 전자금융감독규정 (금융위원회고시 제2026-56호, 시행 2026. 12. 17.). Cited **only** for a group on the `finance` profile. |
| **G** | 행정기관 및 공공기관 정보시스템 안정성 고시 (행정안전부고시 제2026-23호, 시행 2026. 4. 13.). Cited **only** for a group on the `general` profile. |
| **N209** | NIST SP 800-209. Cited for any group. |
| **N53** | NIST SP 800-53 Rev. 5. Cited for any group. |

### Is this evidence at all?

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `evidence.agent-not-reporting` | all | coverage | unknown | the node's agent does not read protection at all, so nothing has been read of it | P |
| `evidence.no-report` | all | coverage | unknown | the agent reads protection and has sent nothing yet | P |
| `evidence.report-stale` | all | coverage | unknown | the newest reading of this node is older than a report may be and still describe now | P |
| `evidence.node-offline` | all | coverage | unknown | the node's agent is offline, so nothing it last said describes now | P |
| `evidence.clock-skew` | all | coverage | unknown | the node's reading is dated ahead of this server, so no time in it can be trusted | P |
| `evidence.declaration-missing` | all | coverage | unknown | the node declares nothing to read, so nothing was read | P |
| `evidence.declaration-unsafe` | all | coverage | unknown | the node's declaration may be written by somebody other than root and was refused rather than read | P |
| `evidence.declaration-malformed` | all | coverage | unknown | the node's declaration could not be read as a whole, so none of it was read | P |
| `evidence.source-not-reported` | all | coverage | unknown | a source this group declares is in no report from its node | P |
| `evidence.source-errored` | all | integrity | needs-work | the tool listed this source's copies and reported an error about the repository itself alongside them | N209 RA-SS-R8, P |
| `evidence.source-unreadable` | all | coverage | unknown | a source this group declares could not be read, and the reason travels with the finding | P, G 제19조제4항 |
| `evidence.services-unreadable` | all | coverage | unknown | the node's service list is stale, absent, or from an agent that does not discover services | P |
| `evidence.profile-unknown` | all | coverage | unknown | this group is pinned to a profile version this server no longer defines | P |

### `coverage` — is anything declared to protect this?

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `coverage.nothing-to-check` | all | coverage | unknown | no member of this group names a data path, a configuration path or a database, so there was nothing to check for cover | P |
| `coverage.no-sources` | all | coverage | not-recoverable | the group holds data and declares nothing that protects it | N209 RA-SS-R1, G 제19조제2항제1호, G 별표 11, F 제13조제1항제6호 |
| `coverage.data-path-uncovered` | all | coverage | not-recoverable | a data path of a member this group protects is covered by no declared source | N209 RA-SS-R1, G 제19조제2항제1호, G 별표 11, F 제13조제1항제6호 |
| `coverage.config-path-uncovered` | all | coverage | needs-work | a configuration path of a member is covered by no declared source | N209 RA-SS-R2, G 별표 11, F 제14조제5호 |
| `coverage.data-directory-unknown` | all | coverage | unknown | a member runs a database whose data directory nothing found, so nobody can say whether it is covered | P |
| `coverage.member-missing` | all | coverage | unknown | a service this group protects is not in its node's service list | P |
| `coverage.replica-only` | data-damage | coverage | not-recoverable | every source covering this member is replication, and a replica copies a deletion as faithfully as it copies everything else | P, G 제19조제1항 |
| `coverage.replica-delayed-only` | data-damage | coverage | not-recoverable | the only cover for this member is a deliberately delayed replica, which holds a deletion off for the length of its delay and is not a point anybody can restore to | P, G 제19조제1항 |
| `coverage.source-other` | all | coverage | needs-work | the only cover for this member is a source outside this product, which it cannot read | P |

### `freshness` — how far back would a recovery have to go?

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `freshness.no-rpo` | all | freshness | unknown | the group has no recovery point objective, so nothing says whether its newest recovery point is recent enough | N209 RA-SS-R6, G 제19조제2항제4호, G 별표 10 |
| `freshness.no-usable-copy` | all | freshness | not-recoverable | nothing usable covers this member, so there is no point to recover it to | N209 RA-SS-R1, G 제19조제3항, P |
| `freshness.point-in-future` | all | freshness | unknown | the newest recovery point for this member is dated in the future, so nothing here says how old the newest real one is | P |
| `freshness.over-rpo` | all | freshness | misses-target | the newest recovery point for this member is older than the group's recovery point objective | N209 RA-SS-R6, N53 CP-9(5), G 별표 10, G 별표 11 |
| `freshness.survival-unknown` | server-failure, site-disaster | freshness | unknown | a newer copy exists and nothing records where it is kept, so whether this event leaves it behind is not known and the recovery point shown is the older one that certainly survives | N209 RA-SS-R6, N53 CP-9(5) |
| `freshness.rpo-zero-asynchronous` | server-failure, site-disaster | freshness | misses-target | the group allows no data loss at all and its standby replicates asynchronously, which can never promise that however small the delay happens to be now | P, N209 RA-SS-R6 |
| `freshness.point-approximate` | all | freshness | unknown | the copy this recovery point was read from records only when it finished, and its tool does not promise the data is consistent at that moment, so the real point is earlier by however long the copy ran | P, N209 RA-SS-R6 |
| `freshness.result-file-stale` | all | freshness | needs-work | a backup wrote its last result longer ago than the window the operator themselves declared for it, which is evidence it stopped running | P, N209 RA-SS-R6 |
| `freshness.archive-stalled` | data-damage | freshness | unknown | WAL archiving is on and has recorded no archived segment for longer than this group allows, which is what a hung archiver and an unwritten database look like alike | P, N53 CP-9 |
| `freshness.archive-off` | data-damage | freshness | needs-work | WAL archiving is off on a primary this group protects, so there is no point in time to go back to between copies | P, N209 RA-SS-R6 |
| `freshness.archive-failing` | data-damage | freshness | needs-work | WAL archiving is on and failing, which is worse than off because somebody believes it works | P, N209 RA-SS-R6 |
| `freshness.no-point-in-time` | data-damage | freshness | needs-work | there is a copy and nothing proves WAL archiving works, so the newest copy is the only point to go back to | P, N209 RA-SS-R6 |
| `freshness.binary-log-off` | data-damage | freshness | needs-work | the binary log is off on a MySQL or MariaDB server this group protects, so there is no point in time to go back to between copies | P, N209 RA-SS-R6 |
| `freshness.commit-not-durable` | server-failure, site-disaster | freshness | needs-work | this server acknowledges commits it has not yet written to disk, so losing the host loses transactions the application was told had succeeded | P, N209 RA-SS-R6 |

### `integrity` — is the copy sound, and does anybody know?

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `integrity.none-verified` | all | integrity | needs-work | no copy of this source has been read back, so it is not known to restore | N53 CP-9(1), N209 RA-SS-R8, G 제19조제4항, F 제13조제1항제7호 |
| `integrity.latest-failed` | all | integrity | needs-work | the newest copy of this source failed, whatever the older ones did | G 제19조제4항, N209 RA-SS-R8, P |
| `integrity.verification-stale` | all | integrity | needs-work | the newest copy of this source that was read back was read back longer ago than a copy should go unverified | N209 RA-SS-R8, G 제19조제4항, F 제13조제1항제7호 |
| `integrity.no-copies` | all | integrity | unknown | this source was read and holds no copies at all, so there is nothing whose soundness could be checked | P |
| `integrity.size-unknown` | all | integrity | unknown | the newest usable copy of this source reports no size, so nothing says whether it holds as much as the copies before it | P |
| `integrity.size-history-truncated` | all | integrity | unknown | this source holds more copies than the agent reported, so its full history was not seen and the newest copy cannot be compared against the ones before it | P |
| `integrity.verification-failed` | all | integrity | not-recoverable | a copy of this source was read back, the read-back failed, and no copy of it has ever been read back successfully | N209 RA-SS-R8, N53 CP-9(1), G 제19조제4항, F 제13조제1항제7호 |
| `integrity.size-drop` | all | integrity | needs-work | the newest copy is under half the median of the earlier copies of its source, which is evidence that something stopped being copied | P, N209 RA-SS-R8 |

`integrity.none-verified`, `integrity.verification-failed` and `integrity.verification-stale` fire on every event, and each is judged **separately for each one**, over the copies that event leaves behind. See [which copies and replicas an event leaves behind](#which-copies-and-replicas-an-event-leaves-behind). The other five read the repository as a whole and are asked once.

### The usability filter: every exclusion names itself

A copy or a replica is either usable evidence of a recovery or it is not, and that is decided before any item reads it. Each exclusion writes one of these findings naming why, so a reader never has to work out which copies were counted.

Copies:

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `copy.undated` | all | integrity | needs-work | a copy carries no finish time, so it cannot be placed in time and cannot be a recovery point | P |
| `copy.failed` | all | integrity | needs-work | a copy the tool itself reports as failed is not evidence of a recovery | G 제19조제4항, N209 RA-SS-R8 |
| `copy.covers-elsewhere` | all | integrity | needs-work | a copy states what it would restore, and what it states does not include the data this source is declared to protect | P, N209 RA-SS-R1 |
| `copy.errored` | all | integrity | needs-work | the tool recorded an error against this copy, whatever it recorded as its result | N209 RA-SS-R8, P |
| `copy.result-unrecognised` | all | integrity | unknown | a copy's result is a word this product does not recognise, so it says neither that the copy worked nor that it failed | P |
| `copy.size-zero` | all | integrity | needs-work | a copy of zero bytes is not a copy, whatever the tool called it | P |
| `copy.future-dated` | all | freshness | unknown | a copy is dated after the reading that found it, so a clock is wrong and no time on it can be trusted | P |
| `copy.base-missing` | all | integrity | needs-work | an incremental or differential copy whose full base is not in the repository restores nothing | P |
| `copy.chain-broken` | all | integrity | needs-work | an incremental copy that starts at a log sequence number no copy beside it ends at continues a chain that is not all there | P |

Replicas, which here means a standby of a `postgresql-replication` source:

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `replica.disconnected` | server-failure, site-disaster | freshness | needs-work | a standby has no running receiver, so it is cut off from its primary whatever its byte counts say | P |
| `replica.catching-up` | server-failure, site-disaster | freshness | needs-work | the primary says this standby is not streaming yet, so it is not keeping up whatever its byte counts say | P |
| `replica.identity-mismatch` | server-failure, site-disaster | freshness | not-recoverable | a standby's system identifier is not its primary's, so it is a copy of a different cluster | P |
| `replica.absent` | server-failure, site-disaster | freshness | needs-work | a replica this group declares is in nobody's evidence: no standby reports for it and no primary sees it | P |
| `replica.point-unknown` | server-failure, site-disaster | freshness | unknown | nothing in the evidence places this standby's recovery point in time, so how much a failover would lose is not known | P, N209 RA-SS-R6 |
| `replica.semisync-fallen-back` | server-failure, site-disaster | freshness | needs-work | semi-synchronous replication is switched on and the source is not waiting for any replica, so a guarantee somebody configured is not being kept and nothing said so | P, N209 RA-SS-R6 |
| `replica.membership-unread` | server-failure, site-disaster | freshness | unknown | this server is in a Group Replication group or a Galera cluster and its membership could not be read, so what replicates it is not known | P |
| `replica.membership-degraded` | server-failure, site-disaster | freshness | needs-work | this server is a member of a group or cluster and is not in the state that group calls fully joined, so it is neither replicating normally nor absent from the group | P |

A disconnected standby is never a recovery point, whatever its byte counts say. `replica.identity-mismatch` is `not-recoverable` rather than `unknown` because it is positive evidence that what an operator believes protects them is a copy of something else. It is not "we could not tell"; it is "we told you, and it is not yours". How far back a connected standby would actually recover to is the next section.

### How far behind a standby is: what places a recovery point and what only bounds it

A standby has applied everything it received, whether it is a millisecond behind its primary or a week. That one sentence is why its own figures cannot show that it is receiving late, and why this engine divides every reading into those that **place** the recovery point and those that only say a distance exists.

| Reading | Who reports it | What it does |
|---|---|---|
| `replay_lag` for this standby | the primary | **places** the point, at the primary's own observation minus the lag |
| replay behind, 0 bytes | the primary | **places** the point at the primary's observation — unless the standby itself says something is waiting |
| replay behind, above 0 bytes | the primary | says the standby is behind and places nothing |
| `pg_current_wal_lsn()` against the standby's received position | both, compared | says the standby is behind and places nothing; counted only where the primary's reading is **no newer** than the standby's |
| nothing waiting to be replayed, receiver connected | the standby | places the point at `last_msg_receipt_time`, **only where nothing from a primary placed it or said it was behind** — which is the usual case when the primary cannot be read at all |
| `last_msg_receipt_time` | the standby | caps every point: nothing newer than the last message taken can be here |
| something waiting to be replayed | the standby | says the standby is behind and places nothing |
| replay paused | the standby | places nothing, whatever else says: nothing received is being applied |

**The primary is the authority on distance.** Where it says this standby is behind and nothing measures that in time, the point is unknown — `replica.point-unknown` carries the byte figure — whatever the standby's own figures would have placed it at. Nothing here turns bytes into time, because nothing here knows how fast a primary writes.

**The two nodes report at different moments and the gap is part of the answer.** Every figure is placed at the observation it was read from, so a lag measured three minutes ago places the recovery point three minutes ago. The primary's write position is compared against the standby's received position only where the primary's reading is no newer than the standby's: read the other way round, the standby had the time between the two readings to catch up, and the gap is evidence of nothing.

**A primary reporting nothing behind beside a standby reporting gigabytes waiting is a contradiction**, and one of the two readings is stale with nothing to say which. The worse of them stands: a standby that reports something unapplied is not caught up whatever the other end says, so the point is unknown rather than now.

The idle case stays right. An idle primary writes no transactions, so a byte-for-byte current standby's last replayed transaction climbs without bound; a connected standby with nothing waiting is placed at the moment its receiver last heard from its primary, which an idle primary still does.

### A recovery point of zero, which no arithmetic can meet

A copy is always in the past and a replica always has something in flight, so an objective of zero can never be met by comparing times. Only synchronous replication promises no loss at all, because only there does the primary wait for the standby before telling the client the commit happened.

- A standby the primary calls `sync` or `quorum`, placed in time and surviving the event, **meets** an objective of zero. "quorum" is synchronous too: the same promise made by a group rather than by one node.
- A standby the primary calls `async` raises `freshness.rpo-zero-asynchronous` **instead of** `freshness.over-rpo`, because telling an operator the same thing twice in two sentences is telling them neither.
- A standby whose kind nobody reported falls through to the ordinary comparison, which an objective of zero loses by however old the point is.
- Data damage never reaches this rule. A replica is no recovery point for a deletion, so an objective of zero against one is a figure the copies miss and the arithmetic says so.

### One engine's reading or another's, the same rules

This engine judges PostgreSQL, MySQL and MariaDB with one set of rules, not three. What varies is the reading each engine can offer; what the rules make of a reading does not vary at all. A new engine is an agent probe, a row in `sourceDatabasePrograms`, and nothing else.

The source kinds that name an engine protect that engine's services and no other's: `pgbackrest` and `postgresql-replication` cover a `postgres` or `postmaster` service, `xtrabackup` and `mysql-replication` cover a `mysqld` or `mariadbd` one. `restic`, `result-file` and `other` name no engine and cover whatever they were declared over, as they always did. Declaring pgBackRest over a MySQL service is therefore read as **not covering it**, rather than as covering it by default: a cover that does not exist reading as one is the failure this product is built to prevent, and it costs nothing to be exact where the engine is known.

One kind covers MySQL and MariaDB together, and one covers Percona XtraBackup and mariabackup together, because the agent detects which engine answered and an operator should not have to get a fork's name right for the product's convenience.

**A reading with no engine is PostgreSQL.** Every report written before this product read more than one engine carries no `engine` field, and empty must go on being judged exactly as it was. Nothing that touches a position, a log or a durability setting may read it as anything else, because the units and the vocabulary differ by engine and a figure read in the wrong unit is a verdict better than the truth.

Four places are genuinely engine-specific, and each is specific for a stated reason:

| Question | PostgreSQL | MySQL and MariaDB |
|---|---|---|
| Is this replica a copy of the cluster this group protects? | The standby's own system identifier, which a physical copy shares with its primary. | What the replica says it **follows**. A MySQL replica is its own server with its own UUID, which differs from its source's by design: reading it PostgreSQL's way would report every healthy replica in the world as a copy of a different cluster. |
| Which of a primary's standbys is this one? | `application_name`, set in `primary_conninfo`. | The identity the source reports for it, falling back to the name and then to being the only one. Neither engine has anything an operator can set to the name this product knows a replica by. |
| How far behind is it? | Bytes of write-ahead log, and the primary's own `replay_lag` in time. | **Transactions.** Nothing in either engine says how many bytes lie between two global transaction identifiers, and neither engine has a counterpart of `pg_stat_replication.replay_lag` at all: a source can say which replicas are connected and nothing about where any of them has got to. The two units live in separate fields, so a distance cannot be read in the wrong one. |
| Is there a point between copies to go back to? | `pg_stat_archiver` and `archive_mode`. | The binary log. There is no archiver to ask, because neither engine ships one. |

The transaction distance is the difference between the source's own count of its executed set and the replica's count of what it has received, both counted by the agent before either set is clipped for reporting. Subtracting two counts is sound only while the replica's received set is contained in the source's, and three things hold that up: the received set is what came from this connection and not the replica's own `gtid_executed`, so transactions the replica ran itself are not in it; a replica following a different server is refused earlier by the identity rule, so the two sets name the same history; and where the arithmetic comes out negative the sets are not comparable — the source was reset or purged below what the replica holds — and the answer is that nothing is known, never that nothing is behind.

### A group or cluster member is not a server nobody replicates

A member of a Group Replication group or a Galera cluster has no replica thread and no standby list: it is replicated by the group. Every reading this product makes of a replica comes back empty on it.

So membership is read, and a member the group calls fully joined — `ONLINE` for Group Replication, `Synced` for Galera — satisfies the question `replica.absent` asks. Without that, every member of a healthy three-node group would read as unprotected, which is a verdict worse than the truth on a site that has done the work. What the membership does not say is where any member stands relative to this one, so nothing places a recovery point from it and `replica.point-unknown` says so.

Membership that could not be read raises `replica.membership-unread` at `unknown`, and is never taken for an absence. A member in any other state raises `replica.membership-degraded`: a member that is recovering, donating or partitioned holds some of the data and serves none of it, and rejoining it is a different operation from failing over to it.

### A deliberately delayed replica, and why the verdict does not move

A replica copies a deletion as faithfully as it copies everything else, which is why `coverage.replica-only` is `not-recoverable` against data damage. A replica deliberately held behind its source is the one exception anybody builds on purpose: for the length of its delay, the deletion has not reached it.

It gets its own rule and the **same verdict**, and the sameness is the decision:

- The delay buys **time to notice** a deletion and stop the replica before it applies one. Nothing in the evidence proves anybody would notice inside it. Reading "recoverable with work" off the existence of a delay would be a verdict better than the truth, which is the one thing this product must never give.
- A delayed replica is not a point anybody can restore **to**. An operator cannot choose a moment; they can only stop the replica before the delay elapses, and then they hold one moment, the one the delay happens to be sitting on.
- Once the delay elapses the deletion is applied like anything else, and the window closes without a sound.

What changes is what the operator is **told**, because an operator who built a delayed replica for exactly this reason deserves to hear what it does and does not buy them, rather than the sentence written for an ordinary replica. The finding carries `delaySeconds`, so the console can say how long the window is.

Where an ordinary replica stands beside a delayed one, the delay buys nothing: the ordinary one applies the deletion at once, so the plain sentence is the true one and it is the plain sentence that is raised.

### Semi-synchronous replication, and the guarantee that stops quietly

Semi-synchronous replication is the only arrangement on MySQL or MariaDB that could meet an objective of zero, and it meets it only while every one of these holds at once: it is enabled, the source is **waiting right now**, the wait point is `AFTER_SYNC`, and this particular replica is one of the ones being waited for.

The second is the one that fails quietly. When the timeout elapses with no replica answering, the source falls back to asynchronous replication on its own, writes a line in its error log, and goes on accepting commits. Nothing tells the application, and nothing tells a monitoring system that reads only whether semi-synchronous replication is *enabled* — which it goes on reporting as true for as long as the server runs. `replica.semisync-fallen-back` is the finding that catches it.

The fourth needs both ends. A source that is waiting for acknowledgements is not waiting for every replica: with `rpl_semi_sync_source_wait_for_replica_count` below the number of replicas, one replica is acknowledged before the commit and another is not, and nothing on the source says which. The replica's own `Rpl_semi_sync_replica_status` is what says it is one of them. So this product calls a MySQL replica synchronous only where **both** ends say so, asynchronous where either end denies it, and nothing where nobody said — which leaves the ordinary comparison to answer, and the ordinary comparison misses an objective of zero rather than meeting it.

`AFTER_COMMIT`, the other wait point, does not count: under it another client can read a transaction that a failover would still lose. MariaDB has no such setting and commits after the wait, which is `AFTER_SYNC` in effect, so it reports no wait point and an empty wait point is read as the promise **only on MariaDB**. On MySQL an empty wait point is a reading that did not happen.

### An incremental copy that starts nowhere

An incremental copy is applied to its base and to every incremental between, in order. One copy gone from the middle stops the restore at the gap, and the copies after it are of no use at all — so an incremental whose chain is incomplete restores nothing past that point, however recent and however well verified it is.

pgBackRest and XtraBackup make that checkable in different ways, and the rules differ only in the question they ask:

| Evidence | The question | Rule |
|---|---|---|
| pgBackRest | is a copy with the base's label present? The label before the underscore in an incremental's own id names the full backup it was taken against. | `copy.base-missing` |
| XtraBackup, mariabackup | does any copy end where this one starts? The tools name no base; what they record is the log sequence number each copy spans, and an incremental's `from_lsn` is its base's `to_lsn`. | `copy.chain-broken` |

Either way the copy stops counting as one anybody could restore, so it no longer answers for freshness or for coverage.

Both stay quiet in two cases, and the silences matter as much as the findings:

**A truncated copy list proves nothing about a missing base.** The cap keeps the newest copies, so a base past it is a cap that bit rather than a repository that lost anything. A site with a long retention would otherwise be told its chain was broken on every round, and a finding that cries wolf every round is how operators learn to ignore the product.

**A figure nobody read is not a figure of nought.** An absent `from_lsn` means the metadata did not say, not that the copy starts from the beginning of the log. Nothing is convicted on a reading that was never taken.

### A copy is placed where it is certain, not where it stopped

A copy made by a tool that reads files while they change is placed at the moment it **began**: anything written during the run may be in it and may not, so the finish time is a recovery point newer than anything the copy can deliver.

pgBackRest is placed at its finish, and the reason is the tool's own promise rather than this product's opinion: the backup carries the write-ahead log needed to make the cluster consistent at its stop point.

XtraBackup and mariabackup promise the same thing, and only for a copy somebody has **prepared**. The tools copy data files while they change and write the redo log beside them; applying that log is a separate command, run afterwards, by hand or by a script. Until it has been run the copy restores to nothing at all, so there is no question of which end of the run to place it at.

So the rule is a property of the copy and not of the tool:

| Evidence | Recovery point | Why |
|---|---|---|
| `tool: pgbackrest` | when it finished | The backup carries the log that makes it consistent there. |
| `tool: xtrabackup`, `xtrabackup.prepared: true` | when it finished | The redo log has been applied, so the copy is consistent as of the run's end. |
| `tool: xtrabackup`, `xtrabackup.prepared: false` | when it began | The log is sitting beside the copy unapplied. Placed at the finish, a copy that will not start at all would be reported as the freshest thing on the node. |
| `tool: xtrabackup`, no `prepared` at all | when it began | A `backup_type` from a release nobody taught the agent. The safer reading of a word this product does not know is the one that promises less. |
| anything else | when it began | Including every tool this product does not know. |

A prepared copy is still only **necessary**. `compressed`, `encrypted` or `partial` each mean somebody has more work to do before the copy is data, and nothing in the verdict reads a prepared copy as a copy that has been restored: `restore-test.not-recorded` fires on every group regardless, because applying a redo log is not reading a copy back.

### Acknowledging a commit is not the same as keeping it

`sync_binlog` and `innodb_flush_log_at_trx_commit` are what a MySQL or MariaDB server promises about a commit it has **already told the client succeeded**. Only one and one mean that commit survives the host losing power. Anything else means some acknowledged commits go with the machine — a recovery point objective the server chose and nobody declared.

This is `freshness.commit-not-durable`, and it is raised for losing the server and losing the site, which are the events where the host is what is lost. It matters more than it looks: **MariaDB ships `sync_binlog=0`** where MySQL ships `1`, so on MariaDB this is the default rather than a choice anybody made.

Both settings unread is not both settings relaxed, and raises nothing.

### The stability rule: bad news at once, good news on proof

A busy primary nearly always has some bytes in flight. Reading a standby as a recovery point only at exactly zero bytes behind made every healthy pair fall back to its last backup and flap, and each flap sent an alert. The rule that replaced it, stated exactly:

> **A missed objective is raised on the first evaluation where the recovery point is past the objective, and is never delayed. It is withdrawn only once the point has come back inside the objective by more than `ReadinessRecoveryPointMargin`.**

The margin is **derived, not chosen**: it is one `ProtectionRoundInterval`, the shortest time any figure in this engine can move at all. A point that has crossed back inside by less than one round has jittered rather than moved. It never exceeds half the objective, so a tight objective can still be met again — a group with a five minute objective would otherwise have to reach three minutes to clear a margin fixed at two.

Nothing is hidden by it. The hold is one-directional, so a verdict getting worse is never delayed by even one evaluation; the finding keeps its own figures; and a group with no previous answer reads the evidence in front of it. The previous answer travels in on `ReadinessInput.Previous` and is read by this rule and nothing else, so the engine remains a function of its input: the same evidence with the same previous answer is the same verdict every time.

### Which copies and replicas an event leaves behind

`freshness`, `integrity` and `location` judge each event only from the copies and replicas **that event leaves behind**. Judging every event from the newest copy anywhere is the fault this section exists to describe: an hour-old backup on the server that just failed, read beside a ten-day-old copy at the other site, read as an hour-old recovery point for a site disaster too, so a bank's site disaster plan looked met by a backup the disaster destroys.

Survival has three answers and never two, because "nobody has said where this is kept" is neither "it is somewhere else" nor "it is gone".

| | data damage | losing the server | losing the site |
|---|---|---|---|
| **a copy** | survives — the event takes the data and leaves the hardware | **yes** if read from another node, or if its location names another site; otherwise **unknown**, never no | **yes** if its location names another site, **no** if it names this member's own, **unknown** if it names none |
| **a replica** | **no** — a replica copies a deletion as faithfully as everything else | **yes** on another node, **no** on the member's own, **unknown** where only the primary's view was read, which reports a connection and not a node | **yes** at another site, **no** at the member's own, **unknown** where either site is unrecorded |

**Losing the server is never "no".** A pgBackRest repository on a mount and one on the node's own disk read identically from that node, so this product says nobody has told it where the copy is rather than that the copy is in the wrong place. A member's site falls back to the group's primary site where the member's own node records none.

What the three items do with those answers:

- **`freshness`** keeps the two apart. The verdict is made on the newest point among what certainly survives. Where something unplaced would place the point later, `freshness.survival-unknown` reports that question beside the verdict in its own sentence. A member whose only cover is unplaced reads `unknown`, never `freshness.no-usable-copy` — which would tell a bank holding a perfectly good backup that it cannot be recovered at all.
- **`integrity`** asks whether the copies restore once **per event**, over the copies that event leaves behind. A repository whose surviving copy has never been read back is no longer vouched for by the copy the disaster takes. Where any copy certainly survives, only those count; where none does, the unplaced ones are examined instead, so recording no location never quietly stops a repository being checked. Where a repository covers a member and an event leaves none of its copies, the item reads `unknown` rather than `ready`: a pass obtained by having nothing to check is the fault `integrity.no-copies` already exists to prevent. The questions no event changes the answer to — `integrity.latest-failed`, `integrity.size-drop`, `integrity.no-copies` — stay asked once.
- **`location`** reads survival from the same pair of rules, rather than its own copy of them. Where the two drifted apart, a group read as off site on the strength of a copy the disaster destroys.

### A file copy's recovery point is when it started

A tool that copies files copies them as they were when it began, so data written after the start may not be in the copy. The recovery point is therefore **the start time** for restic and for result files, and the **finish time only where the tool guarantees consistency at the end** — as pgBackRest does, because it carries the write-ahead log that makes the cluster consistent at the moment the backup finished.

Where a copy records only a finish time, the safer reading is taken (the finish time stands as the point, since nothing says how long the run took) and `freshness.point-approximate` says so: the real point is earlier by however long the copy ran, and the next step is to record when the copy started.

### `location` — nobody has said where the copy is kept

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `location.off-server-unknown` | server-failure | location | unknown | nothing says this member's cover is anywhere but the member's own node | N53 CP-9(3), P |
| `location.member-site-unknown` | site-disaster | location | unknown | nothing records which site this member is at, so nothing can say any copy of it is kept at another one | P, N53 CP-9(3) |
| `location.off-site-unknown` | site-disaster | location | unknown | no cover for this member is known to be at another site, and no copy says where it is kept | N53 CP-6(1), N53 CP-9(5), G 제19조제5항, F 제13조제1항제6호, F 제23조제8항 |
| `location.same-site` | site-disaster | location | unknown | every copy that says where it is kept says this member's own site, which is what the disaster takes | N53 CP-6(1), N53 CP-9(5), G 제19조제5항, F 제13조제1항제6호, F 제23조제8항 |

**This product never says a copy is in the wrong place.** It says nobody has told it where the copy is. A pgBackRest repository on an NFS mount and one on the node's own disk read identically from the node, so `not-recoverable` would be a guess, and a guess in this column is exactly the false confidence the product exists to prevent. Every rule here is `unknown` with a next step naming what to record.

### The restore test

| Code | Event(s) | Item | Verdict | What it means | Basis |
|---|---|---|---|---|---|
| `restore-test.not-recorded` | all | restore-test | unknown | nothing records a restore drill of this group, so no copy of it has been read back | P, N53 CP-9(1), N209 RA-SS-R5, N209 DP-SS-R3, G 제19조제4항, F 제13조제1항제7호 |
| `restore-test.failed` | all | restore-test | not-recoverable | a restore drill of this group was run and the copy did not come back | P, N53 CP-9(1), N53 CP-9(2), N209 RA-SS-R5, F 제13조제1항제7호 |
| `restore-test.unreadable` | all | restore-test | unknown | this group's restore drill records did not read back, so what the last drill came to is not known | P, G 제19조제4항 |
| `restore-test.left-data-behind` | all | restore-test | needs-work | a restore drill left what it restored on the host | P, F 제13조제1항제8호, N209 DP-SS-R3 |
| `restore-test.stale` | all | restore-test | needs-work | the last restore drill of this group that worked is older than a copy of it has to be read back | N209 DP-SS-R3, N209 RA-SS-R5, N53 CP-9(1), F 제13조제1항제7호 |
| `restore-test.setup-changed` | all | restore-test | unknown | the last restore drill that worked no longer describes what this group holds now | P, N209 RA-SS-R5, N209 RA-SS-R12 |
| `restore-test.primary-site-only` | site-disaster | restore-test | needs-work | no restore drill of this group has run at its recovery site, so nothing proves the copies can be read there | P, N209 RA-SS-R5, N53 CP-9(1), F 제23조제8항 |
| `restore-test.slower-than-the-target` | data-damage | restore-test | misses-target | restoring this group took longer than its recovery time target, before anything else a recovery needs | N209 RA-SS-R5, N53 CP-10(4), F 제23조제9항 |
| `restore-test.point-not-measured` | all | restore-test | unknown | the restore drill reached a write-ahead log position the restored database could put no time against | P, N209 RA-SS-R5 |

### Whether a switchover could run

Read from the group's own failover plan, which is the one place that knows what a switchover of a group needs. Nothing here works it out a second time: two implementations of that question would be two answers to it, and a group would read `ready` here and refuse to start there.

A switchover is no part of judging **data damage**, which is the same reasoning as the location item's. A corrupted or deleted row replicates to the standby within the second, so switching over reaches the same damage at the other site; a copy restored from before the damage is the only recovery, and a switchover is not one.

The reading is taken on a slower round than the rest of this page -- an hour -- because building a group's plan reads the hosts' actuator declarations, their power controllers, the group's traffic settings, every service check in the fleet and every group this one depends on. A group added since the last round has no reading, and that reads as `unknown`: see the first row.

**The gaps nobody can close are not counted here.** A gap marked `standing` is on every plan of its kind for ever, because it says something this product does not read or does not do: whether the recovery side can carry the real load (`capacity-unknown`), that no step takes the service address off the host being stopped (`address-held-on-the-old-side`), and that nothing in the plan tells anybody it is happening (`nobody-told`). They are on the plan page, where somebody reading the plan should see them. Counting them in a verdict would leave every group in the fleet reading `needs-work` for good, next to a next step telling whoever reads it to go and close three things that cannot be closed -- which is the same shape of mistake as a gap whose own check could never clear it. Whether the recovery side can carry the load is answered by the item beside this one: by having actually switched over, under load.

| `failover-path.not-read` | server-failure, site-disaster | failover-path | unknown | this server has not yet worked out whether a switchover of this group could run | P |
| `failover-path.unreadable` | server-failure, site-disaster | failover-path | unknown | this group's switchover plan could not be built, so what stands in the way of one is not known | P |
| `failover-path.cannot-run` | server-failure, site-disaster | failover-path | misses-target | a switchover of this group cannot run: its own plan has something blocking in it | P, F 제23조제8항, G 제20조 |
| `failover-path.gaps` | server-failure, site-disaster | failover-path | needs-work | a switchover of this group could run, with things its own plan says are still open | P |

**How old a `failover-path` finding is.** This engine does not build a switchover plan per group on every round -- that is too much work for a sweep over a fleet -- so it reads one at its own cadence and judges every round from what it last read. Every `failover-path.cannot-run` and `failover-path.gaps` finding therefore ends by saying when its plan was worked out, and carries `planReadMinutesAgo` beside its other figures. A gap somebody has just closed stands on this page until the next reading: measured in the field, a management controller was checked and proven, the plan page agreed within two minutes, and this page went on reporting that nobody had ever checked it -- correctly, from an older reading, and with nothing on the finding to say so.

**How old a switchover-record finding is.** The same holds for the switchover records themselves, and for the same reason: they are read on the slower round, and both the records and the verdict that they could not be read are carried forward until the next one. A reader shown "could not be read" cannot otherwise tell a fault that is happening now from one somebody fixed minutes later, so that finding ends by saying when the records were last read, and says plainly that it stands there until the next read whether or not a read would succeed now. This was measured: a read failed at 22:44, the fault was fixed at 22:47, and an evaluation at 22:51 still carried the finding with nothing on it to say the read was seven minutes old and had not been retried.

`failover-drill.not-recorded` says it too, and it is where the age matters most: measured, this page said that nothing records a group ever having been switched over **eight seconds after a drill of that group had switched it over and been confirmed**. That was the correct answer from the reading it had, and nothing on it said the reading predated the drill. An operator who has just run a drill and wants to see it land can open the group's own failover plan, which reads it there and then; this page catches up on its own round.

### Whether it has ever been switched over

A real switch and back, declared, approved by a second person, and held to every proof a real failover is held to. This is the strongest evidence on this page about a site disaster, for the same reason the restore test is the strongest about data damage: everything else is an inference from what some tool said about its own files, and this is the one case where the thing was actually done.

A **real failover counts as evidence** here, not only one declared as a drill: a group that really came up at its recovery centre has shown that it can. It does **not** count as the year's drill. 전자금융감독규정 제23조제10항 asks for a 재해복구전환훈련, an exercise somebody planned, so the date the next one falls due does not move because of a disaster. That reading is this product's own; a firm that wants a real failover accepted as its exercise asks its authority.

Three of these rules are the "not representative" family, and each names exactly what was not rehearsed rather than saying so in general: `service-not-proven` (nothing confirmed the service answered, so there is no second endpoint for 행정안전부고시 제18조제4항's measurement and no proof anything was recovered), `only-attested` (every server was settled on two people's word and none had its power reported off by its controller, so cutting the power has not been rehearsed), and `no-way-back` (nothing came home, so the way back is unproven and whatever was written at the recovery site is still only there).

| `failover-drill.unreadable` | server-failure, site-disaster | failover-test | unknown | this group's switchover records did not read back | P |
| `failover-drill.not-recorded` | server-failure, site-disaster | failover-test | unknown | nothing records this group ever having been switched over to its recovery side | P, F 제23조제10항, G 제20조제1항 |
| `failover-drill.unsettled` | server-failure, site-disaster | failover-test | not-recoverable | this group's last switch was carried out with a server never stopped from writing | P |
| `failover-drill.failed` | server-failure, site-disaster | failover-test | misses-target | this group's last switch did not get to the end | P |
| `failover-drill.service-not-proven` | server-failure, site-disaster | failover-test | needs-work | this group's last switch finished without anything confirming the service answered afterwards | P, G 제18조제4항 |
| `failover-drill.stale` | server-failure, site-disaster | failover-test | needs-work | this group's last switch that stood as a proof is more than a year old | P, F 제23조제10항, G 제20조제1항 |
| `failover-drill.only-attested` | server-failure, site-disaster | failover-test | needs-work | every server in this group's last switch was settled on two people's word and none had its power reported off by its controller | P |
| `failover-drill.no-way-back` | server-failure, site-disaster | failover-test | needs-work | this group was switched over and nothing records it coming back | P, F 제23조제10항 |
| `failover-drill.loss-not-measured` | server-failure, site-disaster | failover-test | unknown | this group's last switch read no position off the standby before promoting it | P |
| `failover-drill.slower-than-the-target` | server-failure, site-disaster | failover-test | misses-target | switching this group over took longer than the recovery time it set, measured from the declaration to the service being confirmed normal | P, G 제18조제4항, F 제23조제9항 |

**When the next one is due.** 전자금융감독규정 제23조제10항 asks a financial institution running a 제8항 recovery centre for 매년 1회 이상 재해복구센터로 실제 전환하는 재해복구전환훈련, and 행정안전부고시 제20조제1항제1호 asks the same of an A1 or A2 system: 연 1회 이상 실전환 훈련. For a group on either, the verdict carries `due`: the last drill that stood as a proof, a year after it, and how long there is. A group that has never had one is **overdue with no date** rather than overdue on a date somebody made up -- there is nothing to count a year from, and an invented date is a date nobody agreed to.

행정안전부고시 제20조제1항제2호 and 제3호 ask an A3 system for a 도상훈련 with a 모의훈련 at least every three years, and an A4 system for a 도상훈련 including a restore of the remotely vaulted data. **This product records neither and does not claim a switchover drill is one**, so for those grades no date is given and neither clause is cited. The `not-recorded` finding still fires, as this product's own rule: a switchover nobody has ever done is a switchover nobody knows about, whatever paperwork applies.

## What a basis is, and what it is not

A basis is what makes a rule more than this product's opinion. A rule with no document is this product's own rule and says so.

**A product rule serializes as `{"productRule": true}`.** It is not an empty object and it is not a document named "product-rule". A client reading `{}` cannot tell a product rule from a field that failed to encode, and the one thing this boundary must never do is look like a bug where it is making a claim about authority. The `document` field is left out rather than filled with a word of this product's own, because every client that shows a document shows it verbatim as the standard's own name, and "product-rule" in that position would read as the name of a standard that does not exist. The same shape is used for the `notChecked` entries and in the CSV, where a product rule is written as `KloudView's own rule`.

**The Korean articles are filtered by profile.** 전자금융감독규정 binds electronic financial businesses and nobody else, and 행정안전부고시 binds public institutions, so each is cited only for a group that chose that profile. A finance group's findings never quote 행정안전부고시 and a general group's never quote 전자금융감독규정. NIST citations and product rules are shown to every group. The filter reads the group's own `profileId` rather than the loaded profile, so a group pinned to a version this server no longer defines still gets the articles that bind it.

Four results of checking the published texts bind this engine, and they are why some obvious-looking citations are absent:

- **전자금융감독규정 names no recovery point anywhere.** Its only mention of 복구목표 is 복구목표**시간**. So no rule under the `freshness` item cites the finance regulation, and no rule anywhere cites it for a recovery point. A finance group's freshness rests on NIST and on this product's own rule, and the silence is the regulation's rather than an obligation nobody wrote.
- **N53 CP-4, CP-9(1) and CP-9(5), and N209 RA-SS-R6 and RA-SS-R7, quantify nothing.** Every figure in them is an organization-defined assignment. None of them is ever cited for a number.
- **N53 CP-6(1) is a same-threat test and not a distance test**, and its discussion says so. It is paired with G 제19조제5항, whose test is also the blast radius (동일한 재해상황에 동시에 영향을 받지 않는 원격지) and not a distance. Neither rule that cites them claims a number of kilometres.
- **F 제23조제9항, which carries the 3시간 and 24시간 figures, is cited by no rule here.** 제9항 opens 제8항 각 호의 금융회사는, so it has two gates and not one, and nothing in this phase prints a recovery-time verdict for it to hang on. It is on the [criteria profiles](api.md#criteria-profiles) as the target a group is measured against, which is a different question.

## The constants, and why each is what it is

Every figure the engine compares against is a named constant in `dr_readiness.go`, and several of them are **derived rather than chosen**. The comments in the file say which, and so does this table.

| Constant | Value | Chosen or derived |
|---|---|---|
| `ProtectionRoundInterval` | 2 minutes | Mirrors the agent. Lives in `docs/contracts/agent-server.json` under `protectionTiming`, because both sides have to agree on it. |
| `ProtectionSourceReadTimeout` | 15 seconds | Mirrors the agent, same contract. |
| `ProtectionRoundWorstCase` | 12 minutes | **Derived.** `(MaxProtectionDatabases + MaxProtectionBackups) * ProtectionSourceReadTimeout` = (16 + 32) × 15s. The agent reads its declared sources one after another, each with its own deadline, so a round in which every source at the caps times out takes this long. |
| `ReadinessEvidenceMaxAge` | **26 minutes** | **Derived.** See below. |
| `ReadinessClockSkewLimit` | 2 minutes | Chosen. NTP keeps a healthy host inside a second; two minutes is one whole round of slack, so ordinary scheduling jitter is not reported as a wrong clock. |
| `ReadinessSizeDropNumerator` / `Denominator` | 1 / 2, so "half" | Chosen. Compression and a quiet day move a backup by tens of percent; a halving does not, and a half is the smallest drop that cannot be explained away. Kept as two integers so the threshold is exact and this page can quote it as "half". |
| `ReadinessSizeDropMinCopies` | 3 | Chosen. How many earlier copies the median needs before a drop means anything. Two is not a trend. |
| `ReadinessArchiveIdleLimit` | 24 hours | **Chosen, and the rule says so.** Nothing in the references quantifies it. A day is a working guess at the point past which an archiver that has produced nothing is more likely broken than idle, and `freshness.archive-stalled` reads `unknown` rather than `needs-work` precisely because the figure carries no authority. |
| `ReadinessVerificationMaxAge` | **one year** (365 days) | **Borrowed.** See below. |
| `ReadinessRecoveryPointMargin` | 2 minutes (`ProtectionRoundInterval`), capped at half the objective | **Derived.** How far back inside its objective a recovery point must come before a missed objective is withdrawn. One agent round is the shortest time any figure here can move at all, so a point that has crossed back by less is jitter and not movement. The cap keeps a tight objective meetable. See [the stability rule](#the-stability-rule-bad-news-at-once-good-news-on-proof). |
| `MaxReadinessHistory` | 100 | Chosen, as `MaxProtectionHistory` bounds a node's. A change row is written only when the signature moves, so this is the list of times a group's readiness was different and not a sample log. |
| `readinessInterval` (in `main.go`) | 1 minute | How often every group is judged again. |

### `ReadinessEvidenceMaxAge` is 26 minutes, and the arithmetic is the point

How old a protection report may be and still be judged from. It is `2 * ProtectionRoundWorstCase + ProtectionRoundInterval` — **twice the worst round plus one interval**, which at the declared caps is 2 × 12 + 2 = 26 minutes.

The doubling is not slack. **A round stamps `observedAt` when it starts and publishes when it ends, and the interval is waited after it finishes.** Write the worst round as D and start one at T: it publishes at T+D, the next starts at T+D+interval and publishes at T+2D+interval. From T+D until T+2D+interval the newest report anybody holds is still the one stamped T. So the round falls **twice** — the stamp is at the start of the first and its replacement does not exist until the end of the second — and the interval falls **once**, between them.

Two shorter limits were tried and both were wrong in the same direction. Ten minutes, to match the inventory's staleness, reports a node whose every source times out as a node nobody read, because such a node publishes a report already twelve minutes old. Sixteen minutes is wrong the same way for ten of those minutes, because it counts the interval twice and the round once. That is the wrong reason on the screen in the one place this product has to be exact. An agent that has actually stopped is caught by its heartbeat instead, and much sooner, which is what lets this limit be this generous.

### `ReadinessVerificationMaxAge` is one year, and the year is borrowed

How long a copy may go unverified before this product stops reading the last verification as evidence that the source restores. **The year is borrowed, not chosen.**

**NIST SP 800-209 RA-SS-R8 is the only reference this engine cites that quantifies anything at all**, and it says to validate backups no less than once per year. Every figure in N53 CP-4, CP-9(1) and CP-9(5), and in N209 RA-SS-R6 and RA-SS-R7, is an organization-defined assignment. So this is the one number in the feature that nobody here had to invent, and it is visibly taken from the document rather than dressed up as this product's judgement. `integrity.verification-stale` cites RA-SS-R8 first for that reason.

## Monotonicity: taking evidence away never improves an answer

This is the property the whole engine exists to have. If it can be broken, some arrangement of missing evidence reads better than the truth. It is subtle in one place, so it is worth stating exactly.

**Taking evidence away never improves an *answer*.** A verdict that is an answer — `not-recoverable`, `misses-target`, `needs-work`, `ready` — never gets better on strictly less evidence.

**But a question becoming unanswerable moves a verdict to `unknown`, and `unknown` ranks worse than `needs-work` and `misses-target`.** So a verdict moving into `unknown` shows up as a *rank increase* while describing a site nobody can vouch for. That move is permitted and is not a fault: a source that was read and is empty says there is no copy, and the same source unreadable says nothing at all, so calling the second an improvement would force the engine to keep asserting the first. The consequence runs both ways: **resolving a question can raise the rank in either direction.** Telling the engine a standby is cut off turns "nobody can vouch for its position" into "it is cut off". Taking the date off a copy turns "the sizes needed to compare this copy may be missing" into "this copy has no date", because the question stops arising. Both cross the `unknown` boundary, and neither is the engine being more certain on less evidence.

In one line, as the property test implements it: **a rank increase is a fault unless it lands on `unknown`.** The other direction is checked too, and is a real fault: `unknown` becoming an answer on less evidence means something was inferred from absence. `unknown` becoming `not-recoverable` is a rank *decrease* and is deliberately not flagged, because that is the engine learning something definite and worse, which is the direction this product is supposed to move in when evidence arrives.

### Which is why `unknown` and `not-recoverable` are different answers and not degrees of one

The line the engine is organised around is **whether the node still asserts something, or has stopped telling us.**

- A backup report still marked `read` that lists no copies is **the tool asserting the repository is empty**. That is a fact about the data, so `integrity.no-copies` and `freshness.no-usable-copy` fire off it as definite findings.
- A source `unreadable`, a node offline, a report aged past `ReadinessEvidenceMaxAge`, an agent that has sent nothing yet — these are **the node declining to say**. They move a verdict to `unknown`.

The two look identical on a screen: both are "we have no copy". Only one of them is a verdict about the data. That is the whole reason the two sit at different ranks rather than at two ends of one scale, and an operator reading a group has to know which of the two they are looking at. The finding's own evidence says which: a definite finding carries the report it was read from, and an `unknown` carries the reason the reading failed.

### Removing evidence and changing a declaration are different axes

Taking a *fact* away is not the same as changing what the group *claims*, and the property is a statement about the first only.

A group that no longer declares a standby has no unanswered question about that standby, so "could not read it" correctly stops being the answer. The same move one step in: losing a node's service list means nothing says whether a member holds data at all, so "nothing usable covers its data" stops being a sentence with a subject. In both cases the group is **protected worse and described completely**, and those are different axes. The property test marks such mutations as premises and never uses one as the second half of a comparison, because the comparison only means something when both sides answer the same question.

### How it is tested, and what that test can and cannot show

The engine's property test builds 46 inputs — a healthy site and 45 single changes to it, each a real way evidence goes missing, a copy moves closer to the event, or a bad fact arrives — and applies each change on top of each other one, comparing the pair against the first alone. It is pairwise rather than anchored at the healthy fixture, because the non-monotonicity this engine actually had lived in the interior rather than at either end. The restore-test rules were held to the same property separately, by a test that takes each part of a passed drill away in turn -- the record, the clean-up proof, a check, the point, the site, the measurement -- and insists the verdict never improves. That test is what found the one real inversion these rules had: "no drill recorded" ranked worse than "the drill no longer describes this group", so deleting the record improved the answer.

The switchover rules are held the same way, by two tests of their own: one takes each piece off a switch that proved everything — the service proof, the way home, the way home's success, the measured position, the proven fence, the ending, the settlement of a server, its age — and one makes the plan reading worse in each direction, from clean to a warning to a blocking gap to unbuildable to not read at all. They are separate from the pairwise harness for the reason the restore-test ones are: they take a piece off a record the healthy fixture does not have, so inside that harness they would be adding evidence and removing it in one move. The first version of them did exactly that, and the pairwise property caught it — the second time on this page that it found a real fault rather than confirming one.

Of the 45 changes, 9 change the group's own declaration rather than the evidence and are never used as the second half of a pair, and 19 record a bad fact rather than taking a good one away and are exempt from the comparison, since new information is allowed to resolve an open question into a definite one. That leaves 17 held to it in both directions, in every pairing with every other change: 15 removals of evidence, plus the two that move a copy closer to the event — moving the copy to the member's own site, and moving the node that holds it to the member's own site. Those two are compared rather than exempted, because the property runs in that direction too: **moving a copy closer to the event never improves a verdict.** They found a real hole on their first run, where a site disaster that left no copy behind made the integrity item read `ready` by having nothing to check. Removing a surviving copy is covered by the `drop a copy` mutation, and by a separate two-copy test that drops the copy at the other site and holds every event and item to the same rule. The absolute rule — no pair ever reads `ready` — binds all 46 whether they are comparable or not.

**The property cannot be demonstrated by breaking a single guard.** Disabling one changes both sides of every comparison equally, so the asymmetry the test looks for never appears. What it detects is one input reading as *more certain* than a strictly less-informed sibling of it, which is a relation between two evaluations and not a property of either. There is no mutation score for it and none is claimed.

## What is not checked yet

Two kinds of thing belong here, and neither is ever counted as a pass.

### The questions listed on every group

Every group carries all four of these, in the API as `notChecked` and on the console under *Not checked yet*. They are the questions this product cannot answer at all yet. None carries a verdict.

**May a group be `ready` while these are unchecked? Yes, and this is the honest answer rather than the comfortable one.** Holding every group below `ready` until all four are answered would make `ready` mean "this product has finished being built", which tells an operator nothing about their backups and makes the whole verdict useless until some future release. So `ready` means, everywhere it appears and in these words: **every check this product makes passes.** It does not mean "this group will recover". The four below are listed beside it on every screen, in every API answer and in the daily sheet, and they are never counted as passing.

There were five. `unchecked.failover-path` -- "whether the failover itself works -- addresses, DNS, routing -- is not read yet" -- is now two items that are read: `failover-path.*` from the group's own plan generator and `failover-drill.*` from what its recorded switches came to. `unchecked.capacity` is the one left that would still have to be true for a real recovery to work.

Neither a restore drill nor a switchover drill closes the other, and two domain tests assert it in both directions: a group with a restore drill that worked still reads as one nothing has ever switched over, and a group that was switched over still reads as one nothing has read a copy of back. They prove different things about different events.

| Code | Text | Basis |
|---|---|---|
| `unchecked.deletion-protection` | Whether a copy can be deleted or expired early is not read yet. | P |
| `unchecked.encryption-keys` | Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet. | N209 RA-SS-R1, N209 RA-SS-R2 |
| `unchecked.capacity` | Whether the recovery site has the capacity to run these services is not read yet. | F 제23조제8항 |
| `unchecked.config-drift` | Whether the recovery side's configuration still matches the primary's is not read yet. | N209 RA-SS-R2, F 제14조제5호 |

### Evidence the agent reports and this phase's engine does not read

Each entry below is something a reader may **not** assume from the absence of a finding. The agent reports these fields; this engine does not read them. They are not rules, none carries a verdict, and nothing on any screen marks them.

- **`replicationSlots[].walStatus`.** A slot reporting `lost` means the primary has already discarded write-ahead log the standby still needs, so that standby can never catch up and will need rebuilding from scratch. This product does not read it. A group can read as recoverable from a server failure on a standby that is permanently broken in exactly this way.
- **`cluster.standby.timelineID` against the primary's.** A standby on a diverged timeline has followed a different history since a promotion and cannot rejoin its primary without a rewind or a rebuild. This product does not compare them. Together with `walStatus: lost`, these are the two ways a standby that looks current is actually unrecoverable, and an operator reading a `needs-work` group should know we did not look for either.
- **`protectionSource.database` against the member's service.** This product checks only that the *engine* matches: a pgBackRest stanza and a PostgreSQL standby protect PostgreSQL. Whether the particular database a source names is the one this service runs is not checked anywhere, because a node reports which database *program* a service runs and not which databases it holds. A source pointed at the wrong database of the right engine reads as covering the member.
- **`copy.covers.database`.** A copy stating only a database name, with no paths, is read as covering the member whose service runs that engine, for the reason above. Only a stated path set is checked against the member's data.
- **`backup.repository.deletable`.** Whether the repository a copy sits in can be deleted by the same credentials that write to it, which is what decides whether ransomware or a mistaken operator can destroy the copies along with the original. This product does not read it, so no verdict here distinguishes an immutable repository from one that is one command away from empty.
- **`cluster.primary.statsResetAt`.** When the primary's replication statistics were last reset. Every byte count and every lag this product reads from the primary's view of a standby is measured from that moment, so a recent reset makes a long-broken standby's counters look healthy, and a recovery point placed from such a lag is placed too near. This product does not read it and cannot tell the two apart.
- **`observation.state` on a service.** The node's own word for whether the service is running, failed or stopped. Readiness judges the copies and the replication of a group, never whether what is being protected is up right now. A group whose database has been down for a week reads exactly as one that is serving traffic.
- **`backup.tool` beyond pgBackRest and restic.** A tool this product does not know is read for its copies and nothing else. None of the tool-specific checks — missing bases, archive mode, stanza identity — applies to it, so a verdict on such a source rests on the copy list alone and is correspondingly thinner. Its absence from a finding is not evidence that the tool-specific checks passed.
- **How many bytes a standby is behind, as a length of time.** A byte distance is read, reported and compared, and it is never converted into a recovery point: nothing here knows how fast a primary writes. A standby known to be behind with nothing measuring that in time reads `replica.point-unknown` rather than a figure, so a reader is told the distance in bytes and that its cost in data is unknown. `syncState` itself is now read, and decides an objective of zero.

Several rules in the table above are also limits of what was read rather than findings about a site, and they are `unknown` for that reason: `integrity.size-history-truncated` where the agent cut the copy list off, `integrity.size-unknown` where the tool reports no size, `copy.result-unrecognised` where a backup tool's own word for a result is one this product does not read, and `coverage.nothing-to-check` where no member names a path or a database at all.

## Where this is read

`GET /api/v1/dr-readiness` is the live verdict for every group a reader may see, and the daily DR sheet freezes a day's verdicts as the record of that day. Both are documented under [Recovery readiness](api.md#recovery-readiness), including the scope rule: **a reader who cannot see every member is shown the group's real verdict**, with only the findings about nodes outside their scope removed. The console pages are described in the [console guide](console.md).
