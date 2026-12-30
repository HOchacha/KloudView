# Switching to the recovery site

[한국어](disaster-switch.ko.md)

This page is for the night a server does not answer and its replacement has to start somewhere else. Read it once before you are on call, and set up [what it needs](#before-the-day) before then.

KloudView does not decide that a disaster has happened. People decide that. What it does is cut the failed server's power, record what two people saw, move the traffic, and ask the service whether it answers. After each one it tells you what that proved and what it did not.

This page is the one-server version, where each action is asked for on its own. Recording that somebody declared a disaster, and carrying a whole protection group over in order behind one declaration and one approval, is [failing a protection group over](dr-failover.md). The two pages share this one's vocabulary.

Each step below names its API route. The [API reference](api.md#power-fencing) has every field, and [the console reference](console.md) has the screens.

## When a server does not answer

Do these in order. **Do not start the replacement before step 4 is settled.** Two servers writing to the same data is worse than one server down.

### 1. Make sure it is the server

Look at another server in the same rack and the same network. If they are silent too, the problem may be the network, and the server may still be running and writing. A silent agent says only that nothing is arriving.

### 2. Read the power state

`POST /api/v1/power-controllers/{nodeId}/check` asks the server's management controller whether the power is on. It changes nothing.

- **On.** The server is running, whatever its agent says.
- **Off, reported as `unknown`.** One reading is not proof. Go on to step 3.
- **No controller, or it does not answer.** Go to step 4.

### 3. Cut the power

**This cuts the power at once, even on a server that is working.** Read the node's name aloud before you send it.

`POST /api/v1/power-controllers/{nodeId}/fence`, with a `reason`. It takes a little over ten seconds, because it reads the power state twice.

- **`fenced`.** The controller reported the power off twice and the server has gone quiet. Nothing read the server itself, so check that its console is dark if somebody can. Go to step 5.
- **`unknown`.** Read `unproven`, then [When a fence proves nothing](#when-a-fence-proves-nothing).
- **`refused`, which arrives as a `409`.** Nothing was sent. `unproven` says why.

**A server in a protection group is not switched off from here while it may hold the group's live primary.** Declare it on the group instead: [the group's failover](dr-failover.md) cuts this power itself. If that cannot wait, switch it off at the rack, at the power strip or on the controller's own screen, and go to step 4.

### 4. If the fence was not proven, send two people

Two different people look at the server and each record what they saw, under their own account. This needs a run of a procedure with a [`fence.attested` step](api.md#server-steps), because a word belongs to one recovery.

`POST /api/v1/runbook-runs/{id}/fence-attestations`:

```json
{"nodeId": "node-r1n10", "state": "off", "method": "pdu",
 "checked": "outlet B14 on pdu-r12-b reads 0 W"}
```

- Check the rack and the label before you check the server. The wrong rack is the mistake the second person is there to catch.
- Say `off` if you saw the power off. Say `isolated` if you took away its network and its storage and it may still be running.
- Write down exactly what you looked at: which outlet, which port, which reading.
- **Each word counts for 30 minutes.** The second person has to give theirs before the first runs out.

If nobody can reach the server and its power cannot be cut, nothing here can tell you that it is off. Whoever is in charge decides, knowing that.

### 5. Start the replacement

KloudView does not do this. Follow your own procedure for the service.

### 6. Ask whether the service answers

`POST /api/v1/service-checks/{id}/run`, on the check for the **replacement**. Read `outcome` and then `notProven`, every time.

Do this before you move the traffic, so that customers are not sent to something that does not answer.

### 7. Move the traffic

`POST /api/v1/protection-groups/{id}/traffic-switch/switch`. Send it once.

Read `oldTtlSummary`. It says how long customers may still be sent to the old address. **`unknown` is the ordinary answer during that time.** It is not a failure and not a reason to send the switch again.

- **Do not switch again after `unknown`.** The first one may have been applied. While the question is open the product refuses a second switch with `409`, and it refuses to delete the switch as well. Neither refusal is something to work around.
- **`answerLost: true` means the request went out and nothing came back.** The DNS server or the load balancer may have carried it out. Nothing here can tell. Read the far end's own record, or wait and look.
- **Then look**, with `POST .../traffic-switch/observe`. It knows how long customers may keep the old address and says so; while that time is still running it answers `unknown`, not `did-not-take-effect`.
- **With a webhook, the whole answer is never `took-effect`.** Read each name under `dns.records`. For what the webhook moved, look at the load balancer.
- **After an unplanned stop, look before you switch.** An attempt reaches disk with the next state snapshot, a few seconds later. A machine that lost power in between comes back with no record of it and will not refuse a second switch.

### 8. Tell the people waiting, and keep watch

Say what is proven and what is not, in those words. Run the service check again after the old TTL has passed. Everything you did, and what came back, is in the audit log.

## Proven, attested, and unknown

These are three different words, and no screen or record uses one for another.

| | What it rests on | What it lets you do |
|---|---|---|
| **Proven** (`fenced`) | The server's own controller read `Off` twice, ten seconds apart, and the server has been silent for 30 seconds | Start the replacement. A `power.fence` step finishes |
| **Attested** (`attested`, with `proven: false`) | Two people said so within the last 30 minutes. Nothing measured it | Start the replacement on their word, with their names on the record. A `fence.attested` step finishes. A `power.fence` step does not |
| **Unknown** (`unknown`) | Nothing. The server may be off, and it may be running | Nothing. Find out more, or send two people |

A request the controller accepted is `unknown`. So is a server that is probably off.

In a procedure, an unproven fence stops the run and asks a person. Somebody other than whoever started the run may then choose `continue`, unless a role lets the same person do both. That is a person taking responsibility and not a proof: the step stays `unknown` in the record, with their name beside it.

The other two verdicts read the same way:

| | Good | Bad | Not known |
|---|---|---|---|
| Traffic switch | `took-effect`: every name gave the new address at every resolver you named | `did-not-take-effect`: every resolver answered, and with something else | `unknown`: a resolver did not answer, the old address may still be cached, or the request was sent and never answered |
| Service check | `answered`: it answered as the check expects | `not-as-expected`: it answered with something else, or its host refused the connection | `unknown` |

**Unknown never means "fine" and never means "down".** A timeout does not say a service is down. It says you were not told. The same goes for a request that was sent: a timeout does not say it failed to arrive, so nothing is sent a second time on the strength of one.

## When a fence proves nothing

Find the line in `unproven`.

| What it says | What to do |
|---|---|
| this server was last heard a few seconds ago, and has to be quiet for 30s | Wait 30 seconds and fence again. The cut is sent again, which changes nothing on a server that is off |
| the request was recorded as going out and no outcome has been recorded since | KloudView stopped or lost its database during the cut. Read the power state, as in step 2. If nobody has switched the server back on, fence again. Otherwise stop and find out who did |
| … holds the live primary of the protection group …, or nothing here can say it is not this one | Nothing was sent. Declare it on that group. If it cannot wait, switch the server off by hand |
| this could not be written down first | Nothing was sent. KloudView's own database is not answering. Try again, or switch the server off by hand |
| this server is still reporting | Stop. The controller says off and the server is talking. The controller may be the wrong one. Send somebody to the rack |
| the controller reports the server is On | It took the request and the server is running. Fence once more, then send two people |
| the controller stopped answering | Read [the next section](#a-controller-that-shares-its-servers-power-supply), then send two people |
| the controller did not acknowledge the request | Fence again. The cut is sent again, which changes nothing on a server that is off |
| the controller was not proven to belong to this server | Nothing was sent. The record may point at another server's controller. **Do not repoint it in a hurry.** Send two people |
| the node has reported no network interface | Its agent has never sent an inventory, so nothing can match it to a controller. Send two people |
| this server does not cut power over IPMI | Cut it by hand and have two people say so |
| a credential is not there, has a loose mode, or is missing a key | Fix the file, as below, and fence again |

### A controller that shares its server's power supply

Some management controllers run from the same power supply as the server. When the power goes, the controller goes with it.

From the outside, that silence looks like a server that is off. It also looks like an unplugged cable, a broken switch, or a controller that has crashed beside a server still writing to your database. The product cannot tell these apart, and neither can you from where you are sitting. So a controller that stops answering proves nothing, every time, however often you try.

If your servers are built this way, plan for step 4 every time. Find out before the day: cut the power to one test server and see whether its controller still answers.

## Before the day

1. **Record a controller for each server** whose replacement you would start. Then run a check on it. The check is what proves the address, the certificate, the login and the match to the server.
2. **Write the traffic switch** for each protection group, naming the resolvers your customers use. A webhook that carries a token needs an `https` URL: over plain http the token is readable by anybody on the path, so KloudView refuses to save it.
3. **Write a service check** for the replacement, not only for the original.
4. **Write a procedure** with an `approval` step before its `power.fence` step. Without one, whoever may start the procedure can cut the power alone. There is [an example to copy](api.md#server-steps). Give its `fence.attested` step enough time to walk to the rack.
5. **Give out the grants.** Two people need `power-fencing:attest`. Decide who holds `power-fencing:fence` and `protection-groups:switch-traffic`. All of these are separate from editing a group.
6. **Look at who may declare.** `GET /api/v1/protection-groups/{id}/declarers` says who on the list has left or been disabled. Whoever holds `protection-groups:declare-authority` can change the list, and [can add themselves](api.md#who-may-declare-a-disaster).
7. **Practise it.** A failed login found in a drill costs a minute.

## Where the credentials live

Each login, key and token is a file on the KloudView server's own host, in `/etc/kloudview/credentials`. They are not in the database, because the database is copied to the recovery site, backed up and exported.

**That also means nothing copies them for you.** If KloudView itself may have to run at the recovery site, put the files there too.

Root can read them, and so can the group the server runs as. Nobody can read one through KloudView: the console and the API show a credential's name and whether its file can be read, never what is in it.

### Put one in place

You need root on the KloudView server's host.

1. Find the number of the group the server runs as. The container's group has its own number, and a group called `kloudview` on the host may have a different one.

   ```bash
   docker compose exec server id -g
   ```

2. Create the directory, once. Use the number from step 1 in place of `<gid>`.

   ```bash
   sudo install -d -m 0750 -o root -g <gid> /etc/kloudview/credentials
   ```

3. Create the file empty, with the right mode, before anything secret is in it. Its name is the reference you type into KloudView: lowercase letters, digits, `_` and `-`, with no dot and no extension.

   ```bash
   sudo install -m 0640 -o root -g <gid> /dev/null /etc/kloudview/credentials/bmc-seoul
   ```

4. Fill it in with `sudoedit /etc/kloudview/credentials/bmc-seoul`. Do not put the secret on a command line, where the shell's history keeps it.

5. Look at the record that uses it. `resolves: true` means the server can read the file. **It does not mean the login is right.** For a controller, run a check. For a service, run its check. A webhook's token and a TSIG key are used for the first time when the switch is sent, so try them in a drill.

To change a login, write the file again. Nothing has to be restarted.

### What goes in each file

Each line is `key = value`. Blank lines and lines starting with `#` are skipped. **A key that is not expected is an error**, so do not add notes as extra keys.

| For | Contents |
|---|---|
| A management controller's login | `username`, `password` |
| A TSIG key for DNS updates | `algorithm`, `keyName`, `secret`. The algorithm is `hmac-sha224`, `hmac-sha256`, `hmac-sha384` or `hmac-sha512` |
| A webhook's headers | One key for each header `field` that names this file, and no others |
| A database login for a service check | `username`, and `password` only if the database asks for one |
| A certificate authority | The PEM file as it is, with no keys |
| A client certificate for a database | The certificate and its private key, both PEM, in one file |

```ini
# bmc-seoul
username = <controller account>
password = <controller password>
```

```ini
# tsig-core
algorithm = hmac-sha256
keyName = kloudview-update.
secret = <base64 key from the DNS server>
```

Give the controller account the right to read and change power, and nothing else. Give the database account the right to connect, and nothing else. **Add a password only to a check that uses TLS.** The product refuses the pair when the check is saved, and does not look again if the password is added to the file later.

### When it is refused

The refusal names the file and the reason.

| What it says | What to do |
|---|---|
| any account on this host can read it, or replace it | `chmod 0640` the file, or `chmod 0750` the directory. Docker creates a missing directory itself, with a mode that is refused |
| its group can replace it | `chmod g-w` it |
| it is not in the directory, and you can see it there | The server's group cannot enter the directory. Check the number from step 1 |
| it is not a plain file | Links are refused. Copy the file in |
| the credential directory is not there | It does not exist inside the container. With the shipped Compose files, point `KLOUDVIEW_CREDENTIAL_HOST_DIR` at the directory on the host; the path inside the container is fixed and is not yours to set |

The product checks the mode and does not check the owner. Keep the files owned by root all the same: whoever owns one can change it.

## Two things this product will not do

**It has no switch that skips the proof.** No setting, field or grant turns `unknown` into `fenced`, accepts a controller's certificate unchecked, or matches a controller to a server by hand. A person may decide to go on without proof, and the record then says that a person did.

**It never writes to your database to see whether it can.** A service check asks PostgreSQL whether it is in recovery and whether its sessions are read-only. A test write could go to the copy you are about to abandon. So `answered` leaves open whether the disk has room, whether your application's account may write, and whether another server is answering the same way. The result says so under `notProven`. MySQL and MariaDB can be written down but are not checked yet, and always read `unknown`: check those by hand.

## Going back

`POST /api/v1/power-controllers/{nodeId}/power-on` switches the old server on. It has its own grant, and nothing does it for you.

**The old server comes back believing it is still in charge.** Its services start with the data it had when it failed. Before you switch it on, make sure they cannot start or cannot reach anything. Then rebuild it from the server that took over.
