# Console guide

The console is a dependency-free ES-module single-page app in `apps/web`, served by
the server from the same origin. There is no build step: `index.html` loads
`src/app.js`, which renders every page and binds every handler.

Every view is a URL, so it can be reloaded, bookmarked, and opened in a second tab.
A deep link visited while signed out returns to that link after login.

| Path | View |
|---|---|
| `/` | Dashboard |
| `/{page}` | A named page, e.g. `/utilization`, `/jobs` |
| `/resources/{id}?tab=` | Resource detail; `tab` is `overview`, `sub`, `hardware`, or `runtime` |
| `/agents/{id}` | Agent inventory |
| `/incidents/{id}` | Incident detail |
| `/failover-plan/{groupId}` | One protection group's failover plan, and the failover while it runs |

## Pages

**Dashboard** — fleet verdict banner, KPIs, group health, and the attention list:
active alerts plus unhealthy resources that have no alert, so a degraded node is
never invisible.

**DR readiness** (재해복구 준비 상태) — the first page under *Issues*, and the one a manager
opens. It answers one question per protection group: if this fails now, can we recover
it, and within the target. **In a few seconds it reads as one list, worst group first**:
one row per group with its overall verdict and one pill per event — server failure, data
damage, site disaster — in that fixed order, with how long the group has read that way.
A manager who reads the list top down and stops at the first row has read the group in
the most trouble. Every verdict is a word and never a colour alone: *Not recoverable*,
*Cannot tell*, *Misses the target*, *Needs work*, *Ready*. A group the server has not
judged yet is not a group with nothing wrong, so it reads as *Cannot tell* and sorts with
the ones nobody can answer for.

Above the list, in a box nobody can miss, and on every other screen that shows a drill:
a restore drill reads one backup back on a host and measures it, and **it is not a
recovery switchover drill** — nothing is failed over, no address moves and nobody is
rehearsed, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or
행정안전부고시 제20조. Under it, on this page and on a frozen day: these five labels and
their order are KloudView's own and not an official standard.

**What *Ready* means here, in these words: every check this product makes passes.** It
does not mean the group will recover. The five questions this product cannot answer at
all are listed under *Not checked yet* on every group, including whether the failover
itself works, and none is ever counted as a pass.

**Opening a group** unfolds what its verdict was read from, in place rather than in a
modal. First its **restore drills**, read when the group is opened rather than with the
page: newest first, each with the stages it timed, the point it restored to, the host and
whether that host is at the recovery site, every check with the host's own sentence about
what that answer proves and what it does not, and — on its own, never folded into the
result — what the drill left behind. An operator deciding whether a restore meets a
target reads the numbers, not a pill. A group whose drills have not been read yet, one
whose records could not be read, and one with no drill recorded say three different
things, because only the third is evidence about the backups. Each drill also carries
what the person who asked for it recorded about restoring a copy of real customer data,
in their own words, where the group's profile asks for one; where it asks and the record
carries none, the row says that in red, and where the rule does not speak to the group
there is no line at all. Then each event with its
verdict, under it each item — what is covered, how recent,
whether the copy is sound, where the copy is, restore test — with its own verdict, and
under each item every finding that fired. A finding carries the reason with its figures,
the evidence with its time and where it came from, the basis (the document and article,
or *this product's own rule*), the next step, and since when it has been true. Nothing is
reduced to the worst finding: the worst item decides the event and the worst event decides
the group, and everything that fired stays on the page. The group's own list of what is
*not checked yet* is under the events, because a question nobody has implemented must
never read as a question that passed. A group whose verdict a reader can see only part of
says so and counts the findings outside their scope; the verdict itself is the real one,
judged over the whole group.

Under the list, the same **services that hold data and are in no protection group** card
the protection group page carries, for the same reason: a service holding data that no
group protects is the first thing a customer has to see, and it belongs on the page a
manager opens as much as on the page an operator edits. The protection group page in turn
gains a **Readiness** column linking here.

**Daily DR sheets** (일일 재해복구 점검표) — the second tab: one snapshot a day of every
group's verdict, the days newest first with a column per verdict, how many groups the
reader sees, whether the day was taken and who signed it off. A day that could not be
taken is on the list with its reason, because a day absent from it reads as a day nothing
was wrong on. Opening a day draws the frozen groups with the same table and the same
unfolding rows as the live page, so a day read back next year reads exactly as it did on
the day. The day downloads as a spreadsheet, one line per finding. Confirming takes a
note and signs the day off, after which it never changes; the console signs the snapshot
it had on screen, so a day taken again while it was being read is refused and read again
rather than signed unseen. Confirming is offered only for a day the reader can see whole,
because it signs for every group the day holds, and not for a day that could not be taken
— in both cases the button says why instead of failing when it is pressed.

**Reports.** *Readiness report* on an unfolded group, *Report* on a restore drill, and
*Report* on the run of a failover open the document a person hands over: the verdict for
each of the three events with its evidence, basis and next step, how it changed day by day,
the drills held and what they measured, what is overdue, and what was not checked. The page
is the document itself, black on white in either theme. *Download in Korean* and *Download
in English* save it as one HTML file that opens and prints on A4 with no network and runs
nothing; use the browser's own print dialog for paper or PDF. Each reading and each download
is in the audit log.

Both pages are Korean and English in plain words, every value escaped and every time
through the shared formatters.
See [Recovery readiness](api.md#recovery-readiness) for the routes and the scope rule, and
[DR readiness](dr-readiness.md) for the rule table, the verdict order and what is not
checked yet.

**Alerts / Incidents** — the alert lifecycle (acknowledge, resolve, delete) and
incident response (timeline, notes, status, linked alerts). The KPI tiles on both
pages are status filters. Ticking the alerts one outage is showing through declares
them as a single incident, whose timeline carries what was done to its resources as
well as what was written into it.

**Judgement sheets** (정기 판정표) — one page per inspection day, the days listed
newest first with their verdict counts and who signed each off. Opening a day shows
one row per resource and check item, 이상 and 판정 대기 first, filterable by verdict.
A row unfolds to the evidence its verdict was read from: the peak and when it was
reached, each stretch the rule's condition held, which of those a silence covered,
and how many minutes of the day went uncollected. Confirming a day takes a note and
signs it off, after which the day never changes. The console signs the version of the
day it had on screen, so a day judged again while it was being read is refused and
read again rather than signed unseen. Confirming is offered only for a day the reader
can see whole, because it signs for every row the sheet holds, and not for a day that
could not be judged. The day downloads as a spreadsheet.
See [Judgement sheets](api.md#judgement-sheets) for the verdict rules.

**Infrastructure Map** — every node boxed by cluster, rack, or label and colored by
load, with per-node CPU, memory, disk, and network. Expand a node for its VMs and
containers. Filter by name or by load state.

**Sites** — where nodes run, written down by an operator: a site's name, its role
(primary, where the services run today, or recovery, where they are meant to come
back) and the nodes assigned to it. A node belongs to at most one site, and a node
another site already holds is refused by name rather than moved, so no site changes
behind the back of whoever is looking at it. Sites never auto-populate from tags: a
site says where recovery would go, which no selector can answer. A site lists the
nodes its reader may see and counts the rest as nodes outside their scope: saving
the form keeps those where they are, and the form says so, because the list it
posts cannot name them.

**Protection groups** (보호 그룹) — an operator saying three things at once: these
services fail over together, this is how fast and how completely they must come
back, and this is what protects their data. The list gives one row per group: its
primary site and the site it recovers to, the standard and tier its figures came
from, its recovery time and recovery point as a person reads them ("3 hours", "5
minutes"), how many services it holds, and what it does not meet. A target of 0 is
an answer — a recovery point of 0 is continuous replication — and a target nobody
has set reads as *Not set*, never as zero.

What a group does not meet is the console's own sentence per finding, written from
the code and the figures beside it: the server's own English sentence carries a
number and cannot be translated as a whole. A *requirement* is a document obliging
its reader and is toned and worded as a breach; a *suggestion* is a figure a
document proposes, or a silence somebody still has to fill, and reads as a
difference from the chosen tier. Each quotes the article it comes from, shown as
the document writes it. A finding never blocks a save: a group recording what it
has today is how a gap becomes visible. A group pinned to a version of its standard
this server no longer defines says so and is judged against nothing, because
reading it against the newest version is exactly what pinning prevents. A group
lists the services and protection sources its reader may see and counts the rest as
outside their scope, as a site counts its nodes.

Under the list, **services holding data in no protection group**, from the fleet
service list filtered to the stateful ones in no group: the node, the service, and
the paths that make it hold data, with a button to put it in a group. It is on the
page rather than behind a filter because it is the first thing a customer has to
see. An empty list says every service that holds data is in a group, and a list
drawn while some nodes could not answer says so and counts them, so "nothing here"
is never confused with "nobody said". The server answers one page of services, and
where more hold data than the table lists the card says how many, because on this
list the number left out is itself the news.

The form writes the whole group down: name, description, primary and recovery site
(which may be *Not chosen yet*, since a group with nowhere to go is worth recording),
the standard, the tier, both targets, whether it carries a core business function,
who answers for it, who may declare a disaster, the services it takes with the order
a recovery starts them in, and one row per protection source. Choosing a standard
rebuilds the tier list, and choosing a tier fills both targets from the table that
tier's standard publishes and shows how the source writes the figure and the article
it is in; where the source names no number the field is left empty and the form says
the choice is the operator's. Each target field says in a line what it is: how long
the services may be down before they are back, and how much recent data a recovery
may lose. A service belongs to one group, and one another group holds is refused by
name rather than moved. The tags that decide who may see and change a group are sent
back as they were, as a site's are.

An edit posts the version of the standard the form showed figures for, so a group
stays pinned where it was through any edit about anything else. A group behind the
newest version says so and carries one tick that moves it; ticking it refills both
targets from the newest version's table, so what is on screen is what gets saved. A
group whose pinned version this server no longer defines opens with that tick
already set, because there is no other version to save it against.
See [Protection groups and recovery criteria](api.md#protection-groups-and-recovery-criteria)
for the criteria tables and the finding codes.

A group's row also carries **Who may declare**, which opens the list of people and
teams that may declare a disaster for it, each with the standing they have *now*: a
person whose account is disabled or who has lost the grant is on the list and shown
as somebody who could not declare today, because the day to find that out is not the
day of the disaster. Where nobody on the list could act, the dialog says so in a box
of its own: a list nobody on it can act on is the same as no list at all. The dialog
names the grant a change needs — `protection-groups:declare-authority`, separate from
editing the group, because somebody who may correct a description is not thereby
somebody who may decide which server gets switched off — and says plainly that nobody
can add themselves, through a team or any other way, so that "add yourself and declare
alone" has no first step.

The row carries three more buttons, each opening the one group in front of the reader
rather than loading every group's plan on every refresh: **Failover plan**, **Traffic
switch** and **Service checks**.

**Traffic switch** (트래픽 전환) — **Where this group's traffic goes**
(`protection-groups:read`) is the one request and the one DNS update an operator wrote
down beforehand, so that moving a bank's traffic
is a reviewed action rather than something typed at three in the morning. A group with
nothing written down says so in a box and offers **Write one down**, because a group
whose traffic nobody has planned is the thing a recovery finds out about on the worst
possible day.

The screen shows the request as it will be sent — method, URL, how the endpoint's
certificate is checked, which header takes its value from which **file**, the body, the
time it is given — and the DNS update: the server it is sent to, the zone, the TSIG key
**file**, each name with what it must answer with and its new TTL, and the resolvers the
result will be checked at. The resolvers are the point of the whole feature and the hint
says so: a server answering its own update agrees with itself and proves nothing. Every
credential is a file name on the KloudView server's own host, shown with whether this
server can read it today, and there is no field anywhere on these screens that could
carry a secret. An https endpoint's certificate is checked against a named authority,
against one pinned certificate, or against this host's own authorities; the form offers
those three and nothing else, and a plain `http` URL carries none of them because there
is no certificate to check.

**An accepted request is never traffic that moved**, and the screen is built so that
cannot be misread. What the far end answered is drawn under its own label, *What the far
end answered*, as *It accepted the request, which settles nothing* or *It refused the
request* — never with an outcome marker — and the sentence saying why is repeated beside
it. The verdict comes only from resolving the names at the declared resolvers. It is one
of three answers, told apart without any reliance on colour: each carries its own **word**
(*Traffic moved*, *Traffic did not move*, *Not known*), its own **text marker** in
brackets of its own (`[TRAFFIC MOVED]`, `{TRAFFIC DID NOT MOVE}`, `<NOT KNOWN>`), its own
border shape on that marker, and its own glyph on the status dot (`✓`, `✕`, `?`). The
colour is the fourth signal and never the only one — in Korean as well, where the
brackets are kept and only the words inside them change. A legend card says what each
answer means for the decision in front of you.

Directly under the answer, and again beside every name, is **how long clients may keep
the old address**, in the server's own sentence. It is the one thing on this screen an
operator acts on — a switch that worked still looks broken for as long as the old TTL —
so it is never a row further down and never behind a disclosure. Beside the number is
where it came from: the server that holds the zone, which is the longest a client may
hold it, or a resolver's own cache, which is a lower bound and marked as one. A name
that did not resolve before the update says the old TTL is **not known** rather than
offering the new TTL as though it answered the question.

**Move the traffic now** (`protection-groups:switch-traffic`) names what it is about to
send before it sends it, and the answer replaces the question in the same dialog, because
what the names answer from outside is the whole point of having pressed the button and a
toast cannot carry it. The second press closes the dialog; it never sends a second update.
**Look from outside** (same grant) sends nothing: it resolves the names and says what they
answer. Writing, editing or deleting what is written down needs
`protection-groups:declare-authority`, the same grant as changing who may declare, because
somebody who may repoint a name can decide which site a customer reaches.

A switch that was started and never heard an answer may already have changed the zone. The
screen draws that attempt in a box of its own, offers **Look from outside** and nothing
else, and says in words that the update is never sent a second time. A 409
`traffic_switch_in_flight` is answered the same way: the refusal is drawn with the look
that settles it, and there is no "try again" anywhere on it.

**Service checks** (서비스 점검) — **How these services can be proved to answer**
(`protection-groups:read`) is the other half of "is the service back?". Until this,
the only answer the product had was the
node's own agent reporting a listening socket, and the panel says what is wrong with
that in its first line: a port being open is not a service answering, and an agent
reporting at all means the node it runs on is the node that was supposed to be dead. A
check is this server going and asking, over the network, from outside the node.

The panel is one card per service the group protects, with every check declared for it:
its name, kind, whether it is asked, where this server dials, what it asks, and the
credential **files** it names with whether this server can read them. **A service with
no check at all gets a card of its own saying so**, because "nothing says how this
service can be proved to answer" is the gap a procedure walks past.

A reading is **Check it now** (`protection-groups:read` — a reader can only ask for an
address somebody with `protection-groups:update` already wrote down, and what keeps a
reader from turning it into load is the server's bound on how many readings run at once).
Writing, correcting or removing a check needs `protection-groups:update`, because the
address it names is the address this server will dial.

What a reading concluded is one of three answers, told apart without colour the same way:
its own **word** (*It answered* 응답함, *Not what was asked for* 기대와 다름, *Nothing was
concluded* 확인 불가), its own **text marker** (`[IT ANSWERED]`, `{NOT AS EXPECTED}`,
`<NOTHING CONCLUDED>`), its own border shape, and its own dot glyph (`✓`, `✕`, `?`). Two
more markers belong to the declaration rather than to a reading, because neither is a
pass and a reader skimming a list has to see them at a glance: `(NEVER CHECKED)`
점검 안 함 and `/SWITCHED OFF/`. Five markers, five opening characters, five border
shapes.

**MySQL is declarable and never checked.** `kind: mysql` is stored and every reading of it
is *Nothing was concluded* with the server's sentence "MySQL was not checked". The
declaration row carries `(NEVER CHECKED)` and the reason in full, and every reading of
one repeats it in a warning box above the answer. The kind is kept so that an operator who
writes down how their MySQL would be proved puts the gap on a screen, rather than the
service looking as though nobody thought about it; a procedure that reads this as a
service being back is reading a check that did not run. A **switched-off** check reads the
same way and never as a pass.

Under the answer comes the server's own sentence, and then **what this reading did not
prove** (확인되지 않은 것), *before* what it did (확인된 것) and above the readings
themselves. Those two labels are the check's own and not the fence's 증명 — a check
proves far less than a fence does, and the weaker word is the honest one. That order is the argument: a
reader who stops after the first green marker is the reader this screen is written for,
and taking "it answered" for "the service is well" is the exact failure that list exists
to prevent. The list is never empty — no check this server can make says a service is
well — and it is never behind a disclosure. Where the server somehow sends none, the
screen says so in a box rather than drawing a reading with nothing beside it. Then the
readings themselves, named the way the engine that produced them names them, because an
examiner asks what was read and not what was concluded from it.

`summary`, `proven` and `notProven` are the server's own English prose and are shown
exactly as sent, under a Korean label, like the fence's two lists and `CriteriaFinding`.

The form follows the kind: a `postgresql` check asks for the database and the credential,
`mysql` for the credential alone, `http` for the method, path, statuses and the string the
body must hold, and `tcp` for nothing. Only the block the kind asks for is sent, because
the server refuses a block belonging to another kind rather than ignoring it, and a block
that is ignored is an expectation the operator believes is being checked. An `http` check
asks with GET or HEAD and the form offers nothing else: a check is a read, and this server
does not POST into a customer's service to find out whether it is up. A check with no
string to look for in the body says in words that the body is then not fetched at all,
which is what makes a check against a load balancer's canned 200 worth so much less.
Nothing on the form could carry a secret: the user name and any password live in a file on
the KloudView server's own host and are named by reference, and the hint says to prefer a
credential with no password at all and let the database decide by its own host-based
rules.

See [the API reference](api.md) for both features' request shapes and refusal codes.

**Failover plan** (페일오버 계획) — a page and not a dialog, at
`/failover-plan/{groupId}`, because it is read in full, it is printed, and a dialog a
stray Escape closes is the wrong place for the one procedure nobody may half-read. It
is the screen somebody reads at three in the morning, under more pressure than they
have ever been under at work, and every rule below follows from that. See [failing a
protection group over](dr-failover.md) for the procedure itself, what each step does
and why the order cannot change; this section is only what the console shows.

**There is one next step.** At every moment the page's first card says the single
thing to do now, with at most one button under it — never a list of options ranked by
likelihood. The whole of that decision is one ordered table in `dr-failover.js`, so
the page cannot grow a second opinion about what to do: the first rule that matches is
the answer, and the last matches everything. In order, the step is to close the fence
gap, to move the group another group depends on, to close the first blocking gap, to
declare, to approve, to wait for the second person, to start, to read the run, or to
read why it cannot be started. The rest of the page is the full picture under it —
every gap, every step, everything the loss figure does not cover — and is plainly not
the instruction.

**A group that cannot be fenced is given no plan at all**, and says why in the
server's own words: not an empty procedure, not a disabled button, nothing. A plan
that fenced nothing would promote behind a server that is still writing, and the page
says that too. Its gaps still carry what would close them, and the by-hand copy still
downloads, because a group with no plan is exactly the group somebody needs the reason
for on paper.

**The step there is no way back from is marked before anybody could run it, never
after.** The marker is drawn on the procedure as it is read, with its own border shape
in mono, and the warning sits ahead of that step in the page rather than beside or
after it: a reader who has met the warning has not yet read the step it is about. It
is on the start confirmation as well, which is the last screen before anything runs.
Past the promote the word is **failback**, never undo and never roll back: there is no
demote in this product, and demoting a cluster that has accepted writes is a second
decision with its own data loss rather than an undo of the first.

**Proven, attested and not known are three answers and they stay three.** Each carries
its own word, its own bracketed marker, its own border shape and its own glyph, the
colour last and never alone, exactly as the fencing screens draw them. *Not known*
never reads as fine and never reads as down: a step that was sent and never answered
looks exactly like one that was never sent. The legend is on the page rather than in
this document, because the person reading it is reading it during an outage and a page
that can be printed has to carry the key to its own markers.

**Declaring** (`protection-groups:declare`) asks what has happened from a closed list,
what you saw, why you are declaring it, and whether this is a drill. Both free-text
fields are required: a declaration with no words is a button press. **Approving**
(`protection-groups:approve-declaration`) is a second grant because the whole of this
step is that one account cannot be both people. It shows how much would be lost as a
figure and makes the approver name it — two radios, neither pre-selected, one for the
figure and one for "it cannot be known" — and the console fills in neither behind
them. The server checks the figure that comes back against what the page showed and
refuses an approval that no longer matches, so an approval is only an approval of a
loss the approver actually read. **Withdrawing** (`protection-groups:declare`, the
declarer's own grant) is offered while the server says it may be, which is until the
first change is made to a host; after that there is nothing to withdraw.

**Starting is gated on the plan's own `mayStart`, which is not the same as holding one
grant.** The start needs `runbook-runs:create` on the group and on every node the plan
touches, plus the grant for every server step the procedure carries — the power fence,
the traffic switch — and no reader can work that set out from the outside. So the
server answers it on the plan, having asked every question the start itself asks, and
where the answer is no the card shows the server's one sentence in place of the button.
A reader who cannot start it is told what is in the way and therefore who to go and
find, rather than being shown nothing or a button that fails when it is pressed. The
start also sends back the `planFingerprint` the plan route gave it, so a procedure that
has moved since it was read is refused rather than run; that refusal reaches the person
in full, because the page can go stale between the read and the press.

**A drill says DRILL and a real one says REAL**, on every screen, in every message and
on every record, in the server's own word and never one the console spells. The word
is in the banner above every screen that has a declaration behind it, on the approval,
on the withdrawal, on the start confirmation, on the running failover, in the by-hand
download and in its filename. The two never share a word, a border shape, a tone or a
sentence, and a declaration whose word did not arrive is drawn as neither rather than
guessed at. The word itself is the same in both languages: translating it would put a
second answer under the one thing nobody may have two answers about.

**Download the by-hand steps** (`protection-groups:read`) is the plan as numbered
instructions somebody can follow with no KloudView at all, because KloudView may be on
the site that was lost. Every line is the server's, unchanged — the console adds
nothing and rewrites nothing, since a paper copy that disagreed with the screen, in
either direction, would be worse than no paper copy. It is written from what is already
on screen rather than asked of the server, so it is a download somebody still gets on
the night they need it. The drill word in the filename and the word on the first line
come from one field and cannot drift apart.

**While it runs**, the same page shows the step in front of the person, what it has
established in those three words, where the group is if it stops there, and what is
safe and unsafe from that state — the ordinary case being that a recovery stops half
way through, not that it runs to the end. The no-undo marking is the one the plan
carried, because it is the same fact and a reader who learnt it there has learnt it
here.

**Power fencing** (전원 차단 제어) — the last page under *Infrastructure*: each server's
management controller, what reading or cutting its power proved, and what two people's
word amounts to when there is no controller to ask.

The table gives one row per controller: the server it sits beside, its address and
system, how its certificate is checked, the credential and authority **file names**,
who recorded it and when. A controller's login lives in a file in the credential
directory on the server's own host; this screen shows the name of that file and
whether this server can read it, and there is no field anywhere on it that could carry
a password — not to the browser, not to a request body, not to an audit record. Every
controller's certificate is checked, either against a named authority or against one
pinned certificate, and the form offers those two and nothing else: there is no way to
record a controller whose certificate is not checked, and the screen does not imply
there is one. A pinned digest is public and the hint says so, so nobody reads the
field as a place for a secret.

A **Redfish** controller is acted on. An **IPMI** controller is recorded and never
acted on: its row says so, carries the server's own sentence about why, and offers no
power button at all rather than a disabled one with no reason beside it. What is
recorded about it can still be read, corrected and removed.

Three buttons, three grants. **Read the power state** (`power-fencing:read`) reads and
changes nothing, and says in words that one reading is never a fence. **Cut the power**
(`power-fencing:fence`) asks the controller to switch the server off hard and requires
a reason, which goes on the record with who asked and what was taken as proof; nothing
is sent until the reason is written. **Switch it back on** (`power-fencing:power-on`)
is a failback and says so — a server coming back while its replacement is running is
how two of them write at once — and asks its own reason. Recording, editing or deleting
a controller needs `protection-groups:declare-authority`, because somebody who can
repoint a controller can decide which server gets switched off. A button whose grant
the identity lacks is disabled like every other, and **What has been asked of this
controller** lists every attempt, newest first.

What an attempt settled is shown as one of four answers, and they are told apart
without any reliance on colour. Each carries its own **word** (*Reported off by its controller*, *Attested
by people*, *Not known*, *Refused*), its own **text marker** in brackets of its own
(`[CONTROLLER SAYS OFF]`, `(ATTESTED, NOT PROVEN)`, `<NOT KNOWN>`, `{REFUSED}`), its own border
shape on that marker, and its own glyph on the status dot (`✓`, `!`, `?`, `✕`). The
colour is the fourth signal and never the only one, so a reader who is colour-blind, a
black-and-white printout and a projector that washes the reds out all still tell a
proven fence from an attested one — in Korean as well, where the brackets are kept and
only the words inside them change. A legend card on the page says what each answer
means for the decision in front of you.

Under the answer, **what this proved** and **what this did not prove**, as two lists of
the server's own sentences, shown exactly as it sent them: each carries the figures it
was measured from, and the console neither paraphrases nor translates them. Then every
reading the controller gave, in order, with a reading it never answered shown as *The
controller did not answer* and the error beside it, rather than as a power state. A
refused attempt says what it refused on — usually that the controller was not proven to
belong to this server, so nothing was sent to it.

**Two people's word that this server is off** appears on a run's own page for each
server a `power.fence` or `fence.attested` step names. It is never drawn with the
proven marker: it carries *(ATTESTED, NOT PROVEN)*, answers *Proven by this product?*
with "No, and it never becomes proven", and repeats that nothing here measured whether
the server can write and that the word runs out. The card shows the server's own
sentence, who has given their word, whose word has run out, how many people it takes,
how long one person's word counts for, and when the pair expires; and a table of what
each person said, how they checked it, and what they actually checked. **Say what you
found** (`power-fencing:attest`) records one person's word: the state (its power is
off, or it can reach neither its storage nor its network), the method from the closed
list the server accepts, and what was checked, which is required because the whole
value of the record is that somebody can weigh it afterwards.

Servers with no controller recorded are listed under the table with a button to record
one, and the card says what that gap costs: a server with no controller cannot have its
power cut from here, and what is left for it is two people going to look — recorded as
attested, never as proven.

**Resources** — the inventory: type, health, group, agent, and last update. Search
matches name, id, type, and tags on the server. A row opens the resource detail. The
*Terminated* chip shows VMs, containers, and processes that stopped being reported;
those records are kept for 30 days and are read-only.

**Resource detail** — a status band of four capacity meters (each with its
denominator and a saturation tick) plus health and alert count beside the name, then
four tabs:

- *Overview* — sparklines of the resource's own metric history over a live, 24-hour,
  7-day, or 30-day window, its active alerts, the tasks and shell sessions run
  against it, and its facts
- *Sub-resources* — descendants only, filtered by type and text. A manually
  registered resource is attached here so it appears under its host and inherits
  scope through the link; agent-discovered children are attached by their own
  inventory and cannot be detached
- *Hardware* — disks and network interfaces
- *Services* — what runs on the node and which of it holds data a recovery would
  have to bring along: name, kind, state, the stateful verdict in words, and each
  candidate path with the signal that found it. Missing services sort first, then
  failed ones. Filterable by state and by stateful, searchable. A row opens a
  dialog to confirm or correct the verdict, the data paths and the health check;
  the discovered facts stay on screen beside the correction and are never replaced
  by it. Containers appear here as services of the node, because a recovery plan
  needs them in one list; they remain resources with their own pages as well. VMs
  and processes do not. When the agent is older than service discovery, or its
  report is stale or unreadable, the tab says which of those it is and falls back
  to the node's last unit list rather than drawing an empty table — only a report
  that answered says the node runs nothing. A service running a database whose
  data directory nothing found reads as holding data, with "database data
  directory not found" and the program's name under the verdict: the packages
  start mysqld, mariadbd and redis-server with no path on the command line, and
  the operator is the one who can fill it in. A node whose container runtime is
  installed and would not answer says its containers could not be read, and
  names the runtime: its containers are missing from the table, so the table is
  not the whole of what the node runs. A host with no runtime installed says
  nothing of the sort

**Utilization** — capacity-aware usage: headroom, idle and saturated nodes,
rightsizing candidates, and a linear-regression capacity forecast. The *Workloads*
tab covers what runs on the nodes — VMs, containers, and processes — with the usage
each type reports; a resource that reports none shows a dash rather than zero.

**Logs** — the *Live stream* tab shows what agents ship continuously: warnings and
worse, plus authentication activity at any severity, with severity counts across
every priority so ordinary volume is visible. The remaining tabs read a wider window
from a node on demand. Secret values are masked for anyone without the
`logs:read-raw` permission; usernames, source addresses, and commands are not.

**Agents** — enrolled agents, their inventory, and the per-agent hardware and
runtime detail. The page leads with what the fleet is running against the version it
was told to run, and names any agent whose turn in the rollout has passed without
taking the build.

**Remote shell** — approval-gated terminal sessions. A session is requested with a
reason and approved by another user, or by the requester where their role names
`terminal:approve-self`, and every session is recorded. The recording dialog
replays the session as a terminal screen.

The session is a screen rather than a transcript, so full-screen programs draw
normally, and its panel follows the operator between pages instead of ending when the
shell page is left. A session ends when the console holding it goes away, and the row
records when.

**Automations** — runbooks and their executions. An execution shows each step's
outcome with the agent's raw payload behind a one-line summary.

**Runs** — a written procedure being carried out, for an operator who is already under
pressure. The list puts live runs first whatever their timestamps say, and each row says
what state the run is in, which step is happening now, and which nodes it touches.

A run's own page answers four questions without scrolling: what is happening, what is
next, what needs you, and how to stop. While the run is live a bar stays at the top of the
page carrying the state, the current step and a red **Stop the run**, so the stop button
is never somewhere an operator has to go looking for. The bar disappears once the run has
finished, because there is nothing left to stop.

Below it, *Where this run stands* gives the procedure's version, the targets, who asked
and why, and the current and next step. When the run is waiting at an approval gate, the
approval card repeats the version, the targets and the expiry, and the dialog repeats them
again, so what is being approved is on screen at the moment of approving rather than
remembered from a previous page. Each step block carries its number, its kind, its state
and, for the step happening now, what it will do if it fails. Finished steps carry the
node's own answer as evidence.

A check that follows an action is marked **Waiting for a new reading** rather than drawn as
though something were wrong: the engine will not read such a check off a fact the node
collected before the action, so it rests until the node reports again, which is about
twenty seconds. Its evidence line is labelled *Waiting for* in place of *Evidence*, because
it says what the step is waiting for rather than what it found. The dry run marks the same
checks, since the wait is time the operator will be spending.

A run the engine handed over leads with **A person has to decide**: the step it stopped on,
the last thing the node said about it, when that was, and the three choices beside that
reading — carry on from the next step, run this step on the host again, or record this and
stop. Each button carries the line that says what it does to the host, because "again"
really does send the action a second time. The dialog repeats the reading and asks what was
found on the host; nothing is recorded without it. Where the run has passed its time limit
the dialog also asks how many seconds to give it, within the four-hour cap.

A run whose record touches a node outside the reader's scope is marked **Parts hidden**
with a count, rather than being drawn as though it were complete. The record downloads as
JSON or CSV from the same page.

**Service recovery** — a service that is not running carries a **Recover this service**
button, beside it in the node's *Services* tab and on a service alert in the alerts list.
An alert is treated as a service alert only where the rule that raised it watches service
units: an alert's unit field carries a process, a port and a mount path too, and a
recovery must not be offered for a port. The button opens the proposal and starts nothing.

The proposal is everything a person needs before approving, on one screen: the verdict as
a word, the one sentence under it, every fact the verdict rests on with its reading, where
it came from and when, what the service needs with the one to recover first named, this
host's own answer about restarting it, the database warning where there is one, everything
that would refuse the run, and the procedure step by step with what each step checks or
does. Where no built-in procedure fits the verdict — a service that is running, or a node
whose report is missing or too old — it says which and offers nothing.

Three things the product cannot know are written on it rather than left to be inferred
from a quiet screen:

- The host's allow list has **three** answers, not two. An agent that did not report its
  list has refused nothing, so the screen says the answer is unknown and that this is not
  the same as no. Where the host does say no, the exact `KLOUDVIEW_ALLOWED_SERVICES=` line
  to put in the agent's environment file is shown with a copy button; nothing in the
  console can widen a host's allow list, and the line says so.
- A service that runs a database warns, lists what is known — the program, where its data
  is, the role of the site the node is in — and then names what the product does not read:
  whether the server is a standby, whether it is replaying its log, and whether it is one
  member of a protection group. Each of the three says what restarting it anyway could do.
- The moment a failure *began* is between two readings about five minutes apart, so the
  record marks it as a thing nobody can know and says why, instead of showing a time.

**Dry run** on the proposal is the ordinary dry run against the built-in procedure.
**Request this recovery** asks for the run and opens it; the reason is required, because
the record answers "why" as well as "what".

**Copy as an editable procedure** stores the steps on screen as a runbook of your own,
which you can then edit and run like any other. It needs `runbooks:create`, because it
writes one. The copy keeps the risk the built-in declares, since the server refuses a
restart step at any lower risk and the two must not be able to disagree. It copies the
steps the person read rather than asking the server for them again, which could answer
with a different procedure. Nothing is started by a copy.

A run that was asked for this way carries two more cards on its own page. *What this
recovery is about* is the verdict and the evidence **as they stood when the recovery was
asked for** — it is never read again, and the card says so, because a record that silently
restated the present would not be a record. *Recovery record* is the times the recovery is
measured by, each marked measured, not knowable with the reason, or absent from the
record; what each step recorded; who approved and why; and the whole record as a JSON or
CSV download.

Every time the node's own clock said — when systemd says it went down, when it entered
active — is labelled as the node's clock wherever it appears. The console never compares
it with the server's clock, and where systemd reports no such time it says so rather than
showing a dash that could be read as zero.

**Dry run** shows the whole procedure — every step, its targets, what it would check, what
it would do on failure, and anything that would be refused — under the heading *Nothing
has been started*. It is the way to read a procedure against a real fleet without touching
it.

**Asking for a run that restores customer data.** When the procedure chosen starts a
restore drill, the request form carries a **customer data** block: 전자금융감독규정
제13조제1항제8호 in plain words, in English and in Korean, what it forbids, what it allows,
what a restore drill actually does, the 제13조제1항제7호 obligation beside it, and the
sentence saying that whether a drill is a test under 제8호 is for the institution and its
regulator to decide and KloudView does not decide it. Under that, a box for the person
asking to record, in their own words, on what basis the drill is allowed. The block
follows the procedure chosen — a service restart does not ask — and the server refuses a
drill on a group that pinned the finance profile until something is recorded. What is
written is sent with the dry run as well, so the plan can be read with the answer in
place, and is kept word for word on the run, in the audit entry and on the drill record.
Nothing in the console reads it.

**Task history** — every operation run through an agent, filterable by status from
the KPI tiles and by task, target, requester, or reason.

**Settings** — User Management (users, teams, roles, scopes, role bindings), Group
Management (node groups, dynamic groups, tags), Unmanaged resources, Alerting (rules
and delivery), and the Audit log.

## Behaviour

- **Auto-refresh** — every 10 seconds, in place. Skipped while a dialog is open, the
  tab is hidden, or a field has focus, and run once more as soon as a hidden tab
  comes back to the front.
- **Sessions** — a session that expires or is revoked returns the tab to the sign-in
  screen saying so, rather than counting the refused requests as an outage.
- **Destructive actions** — a delete confirms first and names the record it is about
  to remove, since it is offered from one row among many that look alike.
- **Pagination** — page size is derived from the viewport, so a table fills the
  window without a long scroll and re-fits on resize.
- **Permissions** — a control whose action the identity lacks is disabled rather than
  failing on submit. The mapping lives in `src/policy.js`. Starting a failover is the
  one action the console does not gate from that map, because it needs the grant for
  every server step the procedure carries and no reader can work that set out from the
  outside: the plan route answers `mayStart` for the reader who asked, and the page
  shows the server's refusal in place of the button.
- **Status without colour** — every status dot carries a glyph for its tone (`✓` ok,
  `!` warning, `✕` critical, `?` unknown, `▸` information), and a verdict is a word
  before it is a colour. Where telling two answers apart decides whether a replacement
  may be started — the four answers a fence can end on, the three a traffic switch can,
  the three a service check can, the three a failover step can be in (proven, attested,
  not known), the step a failover has no way back from, and the two markers for a check
  that is declared and not asked — the console adds a bracketed text marker whose
  opening character differs and a border shape of its own, so a printed page carries the
  difference. The markers share one class, `.fence-mark`, because there is one way this
  console draws a verdict and a reader who has learnt one marker has learnt them all.
  DRILL and REAL are the same pair of signals used for the one distinction that is not a
  verdict, and they may never share a shape: a drill mistaken for a real failover, or a
  real one mistaken for a drill, is the worst thing these screens could do.
- **Scope** — taken at sign-in from the paths `auth/me` reports for the identity, and
  sent on every request. A remembered choice is kept while it is still one of them.
- **LIVE / OFFLINE** — reachability, not permission: the badge turns only when nothing
  answers. A page this identity may not read shows its own empty state instead.
- **Names** — a page whose heading is somebody's data (a node, an incident) shows it as
  typed; Title Case is for the console's own headings, not for identifiers.
- **Silenced alerts** — a silence stops the paging, not the condition. Resource health
  leaves silenced alerts out, so a node under planned work stops colouring the map red;
  the dashboard verdict counts them instead of reading all-clear.
- **Maintenance** — a resource page's *Maintenance…* opens a silence naming that resource
  (and, by default, the VMs and containers it hosts) for 1–24 hours; while it runs the
  resource shows `maintenance` instead of an alert or stale colour, and *End maintenance*
  closes the windows that name it. An alert row's *Silence…* opens a window for its resource.
- **Language** — English and Korean, toggled in the topbar. Translation happens at
  the single `setHTML` choke point in `src/ui.js`, so every view, dialog, and toast
  is covered by the dictionary in `src/i18n.js`.

## Layout of the source

| File | Contents |
|---|---|
| `src/app.js` | Pages, the action dispatcher, `bind()`, routing, data loading |
| `src/components.js` | Shell, navigation, page head, KPI tiles, cards, icons |
| `src/state.js` | The single mutable state object |
| `src/runbook-runs.js` | Run views, the recovery proposal and the recovery record, and their vocabulary |
| `src/power-fencing.js` | Management-controller views, the four fence answers and their markers, attestation and declarer views |
| `src/traffic-switch.js` | A group's traffic switch: the plan, the three answers and their markers, and what each name answers from outside |
| `src/service-checks.js` | How a group's services are proved to answer: the declarations, the three answers and the two markers for a check that is not asked |
| `src/dr-failover.js` | A group's failover: the one next step as an ordered table, the three certainty answers, the drill marking, the procedure with what each step leaves behind, and the declaration forms |
| `src/policy.js` | Action-to-permission mapping |
| `src/api.js` | Fetch wrapper and cursor-following collection loader |
| `src/i18n.js` | Korean dictionary and dynamic patterns |
| `src/navigation.js` | Sidebar sections and their pages |
| `src/theme.js` | Light and dark selection, persisted per browser |
| `src/ui.js` | `setHTML`, escaping, label-to-field pairing, formatting helpers |
| `styles.css` | All styling, including the light theme |

## Tests

```bash
cd apps/web
npm test          # unit tests for components, policy, and helpers
```

`make test-e2e` drives the console in a browser against a stack of its own: it builds
the agent binaries and the server image, starts PostgreSQL, the server and two agents on
port 8099, runs `e2e/walkthrough.mjs`, and removes all of it afterwards. Nothing is left
behind because nothing of it is shared.

| Variable | Default |
|---|---|
| `KLOUDVIEW_E2E_BASE` | `http://127.0.0.1:8099` |
| `KLOUDVIEW_E2E_PASSWORD` | `e2e-admin` |
| `KLOUDVIEW_E2E_SHOTS` | unset; a directory turns on screenshots |

A console error, an uncaught exception, a failed request or any 4xx fails the run, so a
page that renders while its own scripts are erroring does not pass.
