# Recovering a service

This page explains what KloudView says about a service that is not running, what
it will and will not do about it, and what it cannot know. Read it once before
you are on call. For the API, see [the service recovery section of the API
reference](api.md#service-recovery). For the screens, see
[the console reference](console.md).

A recovery takes one approval. You read what is wrong and the procedure that
fits, you approve once, and the product captures evidence, restarts the service,
and proves it came back and stayed up. If it cannot prove that, it stops and
hands the run to a person with the evidence attached. It never starts a run on
its own.

## What the product says is wrong

A service gets one of seven verdicts. Each one carries the facts it rests on,
with the time each fact was observed and where it came from.

| Verdict | What it means |
| --- | --- |
| Running | The node last reported the service active. |
| Stopped | The service is down and systemd recorded no failure for its last run. |
| Failed | systemd recorded a failure for the last run. |
| Restarting over and over | systemd has restarted the service several times in the last few minutes and it is still not up. |
| Something it needs is down | A service or a mount this service requires is down. |
| The node is out of disk or memory | A reading on this node is at its limit, so a restart cannot succeed. |
| Not known | The facts are missing or too old to judge. |

The verdicts are read in a fixed order and the first one that holds wins. Disk
and memory come before everything else, because a node with no space left cannot
be fixed by restarting anything. A dependency that is down comes next, because
restarting a service that waits on something else makes nothing better. The
restart count stays in the evidence either way, so a service that is looping is
never hidden. It is reported under the verdict that names the cause.

"Not known" is a real answer and the product uses it. A node that has gone quiet
says nothing about what runs on it now, and the product will not read silence as
"everything is fine".

## What systemd can and cannot tell you

The product reads five fixed properties from each service unit, and nothing
else. It reads them. It never writes them.

systemd can tell you:

- whether the last run ended in a failure, and which kind;
- how many times systemd itself restarted the service;
- when the service last became active, and when it last became inactive;
- whether the unit is enabled, disabled, or masked.

systemd cannot tell you who stopped a service, or whether a person stopped it at
all. A service that is inactive with no recorded failure covers three cases at
once: somebody ran `systemctl stop`, the program exited cleanly on its own, or
it has not been started since the machine booted. The product reports all three
as Stopped. It does not call any of them a failure, and it does not guess which
one happened.

Two limits are worth knowing before an incident.

**A blocked service looks exactly like a stopped one.** When systemd refuses to
start a service because a unit it requires has failed, the service reports
inactive with no recorded failure. That is the same reading as a service
somebody stopped by hand. The only thing that tells them apart is the state of
the unit it requires, which is why the product checks dependencies before it
calls anything stopped, and why the dependency it names is the thing to look at
first.

**A stopped service that is not enabled can vanish from the list.** systemd
keeps a unit in its list only while it holds it loaded. A unit that nothing
references and nobody has enabled is released once it stops cleanly, and the
node then reports no such service at all. The product reads that as Stopped for
a service an operator has already confirmed, and says in the evidence that it
cannot tell "stopped" from "no longer installed" from the list alone. For a
service nobody has confirmed, the verdict is Not known. Services that are
enabled, which is almost every service worth recovering, stay in the list when
they stop.

## What each procedure does

Five procedures are built in. Each one is an ordinary written procedure. You can
read every step before you approve it, run it as a dry run that changes nothing,
and copy it into a procedure of your own to adapt.

Copying stores the steps you are looking at as a procedure you own, which you can
then edit and run like any other. It needs permission to create a procedure, and
it starts nothing. The copy is a snapshot: later changes to the built-in do not
reach it, and changes to your copy do not reach the built-in.

The product sends a node a short, fixed list of requests: read a log, read a
service's state, refresh its inventory, restart a service, start one, hold one
stopped and let it go again, promote a PostgreSQL standby, and add or remove a
declared address. There is nothing else, and none of them carries a command, a
path or a shell. Everything past reading a state needs the privileged helper on
the host, which does only what a root-owned file on that host declares. See
[docs/actuator.md](actuator.md).

### Recover a stopped or failed service

The approval comes first and covers the whole procedure. After you approve, the
product checks that the node is reporting, captures the node's error log for the
last half hour, checks each service it requires that the node reported on,
restarts the service, waits for it to become active, checks that its port is listening if
one is set, and then watches it.

A port check is a check that something is listening on the port, and nothing more. It
is not a reply: a service can hold its socket open while answering every request with an
error. Even a health check declared as HTTP is checked this way, because a recovery
procedure makes no request of a service. The step says so in its own name. To ask a service
whether it answers, use a [service check](api.md#service-checks), which is separate from
these procedures.

The watch is the step that matters. A service that starts and dies again is not
recovered, so the last step waits until the service has been continuously active
for the watch time. A service that bounces starts its clock again, the step runs
out of time, and the run stops and hands over. It is never reported as a
success.

### Recover a database service

The same procedure with a second approval immediately before the restart, and a
warning you must read first.

Restarting a database can make a failure worse. Restarting a standby, a server
in recovery, or one member of a protection group can make it much worse. **The
product cannot read any of those three today.** The warning says so in words. It
tells you what it does know: which database program the agent found running,
which data paths it found, whether the data directory is unknown, the role of
the site this node is in, and whether an operator has confirmed the service. It
does not tell you whether this server is a standby, because nothing in the
product reads that yet. Check that yourself before you approve the second step.

### Collect evidence on a service that restarts over and over

This procedure never restarts anything. It captures the log and then checks
whether the service is active, which is expected to fail, and the run stops and
hands over with the evidence attached. That is the procedure working, not a
malfunction.

A service that systemd has already restarted several times will not be fixed by
restarting it again. Something is making it exit. Read the captured log.

### Recover what a service depends on

This procedure does not restart the service that is waiting. It captures the log
and then checks each dependency in order, so the first one that is down fails
its check and the run stops naming it. That is the thing to recover first. The
proposal names the same one, and offers you the restart procedure for it.

A dependency the product could not read is named in the proposal but not
checked, because a check on it could never pass. Targets are the usual case:
almost every service requires `sysinit.target` or `network.target`, and the
product reads service units, not targets. Prep tasks are read: a one-shot unit
that sets something up before a service starts is listed like any other unit,
and when one of them fails it is exactly what is holding the service down.

If two services require each other, the product reports the cycle and names the
units in it rather than picking an order. Nothing in the product can break a
cycle. A person has to.

### Collect evidence on a node out of disk or memory

This procedure never deletes anything and never frees anything. It captures the
log and checks whether the reading has come back below its limit. Clearing space
is your decision and your action.

## Before you ask for a recovery

The proposal tells you three things before you ask for anything.

**Whether this host will allow the restart.** Each agent restarts only the
services named in its own `KLOUDVIEW_ALLOWED_SERVICES` setting. The server cannot
change that list and cannot widen it. If the service is not on it, the request is
refused before anything is sent, and the proposal shows the exact line to put in
the agent's environment file.

To widen the list on one host:

1. Open `/etc/kloudview/agent.env` on that host.
2. Replace the `KLOUDVIEW_ALLOWED_SERVICES` line with the line the proposal
   shows. It keeps the names already there and adds the one you need.
3. Run `systemctl restart kloudview-agent`.
4. Reload the proposal. The allow list now reads as allowed.

If an agent is too old to report its allow list at all, the proposal says so.
The request is not refused in that case, because "nobody said" is not "no". The
restart will fail on the agent's own check if the service is not allowed, and the
run will hand over.

**What would stop the run.** One node carries out one procedure at a time, and
one action is sent to one node only so many times an hour. The proposal lists
every limit that would refuse this run, before you ask.

**What the procedure would do.** Run it as a dry run. Nothing is sent, and you
see every step, what each one checks, and what would be refused.

## The record

Every run has one page and one download, in either JSON or CSV. All of them say
what failed and since when,
who asked and who approved and why, each step with the evidence it left, how the
run ended, and the times.

The times are these.

| Time | What it is |
| --- | --- |
| Failure seen | When the product read the facts the run was asked on. |
| Down since | What systemd said, on the node's own clock. |
| Requested | When a person asked for the run. |
| Approved | When a person approved it. |
| First action | When the first request that touches the host was sent. |
| Proven recovery | When the last check passed, on a run that succeeded. |

Every time but "Down since" is the server's own clock. "Down since" is the
node's, and the record labels it as the node's. systemd reports no time at all
for a service that has never run, so "Down since" is often empty. The record says
so rather than showing a zero.

**When the failure began cannot be known.** The product reads a node's services
about every five minutes, so a failure began somewhere between the last reading
that said the service was running and the first that said it was not. Where
systemd reported a time, "Down since" narrows it. Where the service was already
down when the agent was installed, even that window is unknown. The record says
which times were measured and which cannot be known, so you never have to work
out which is which.
