# Console metrics

This page lists every number the console draws from agent samples: which agent reading it starts from, how the server combines it, its unit, and its bucket. The "?" beside each metric card opens a short form of the same text.

## What an agent sends

Every agent sends one host sample per tick, every 10 seconds by default (`KLOUDVIEW_INTERVAL`). It carries:

| Field | Reading on the host | Unit |
|---|---|---|
| `cpu` | Share of `/proc/stat` time that is not idle, over the tick. iowait counts as busy. | percent |
| `memory` | `MemTotal − MemAvailable` over `MemTotal` from `/proc/meminfo`. With no `MemAvailable` the agent uses `MemFree + Buffers + Cached + SReclaimable − Shmem` as available. | percent |
| `disk` | The root filesystem only: `statfs("/")`, `(blocks − available to users) / blocks`. Blocks reserved for root count as used. Other mounts are separate `fs_*` readings. | percent |
| `networkRx`, `networkTx` | Cumulative bytes, summed over the uplink NICs. An uplink is an interface with hardware behind it. Bridges, bonds, VLANs, taps and veths are left out, so a forwarded byte counts once. A host with no physical NIC sums every interface except loopback. | bytes, a counter |

The host sample can also carry `ping_loss_<target>` and `ping_rtt_<target>`, the loss and mean round trip of the last ICMP round to a target a ping rule names. The agent probes every 60 seconds on its own goroutine, and each sample carries the latest round, so the same values repeat until the next round. They exist only for alert rules: no console card draws them. See Ping rules in [API](api.md).

Guests and processes get their own samples:

| Resource | CPU | Memory | Disk | Network |
|---|---|---|---|---|
| VM | Share of its vCPUs, from libvirt CPU time | Share of its current memory, minus the balloon's unused | none | the guest's interfaces |
| Container | Share of the host's cores, from the cgroup | Share of its limit, or of host memory with no limit | none | the container's interfaces, as counters |
| Process | Share of the host's cores | Resident memory as a share of host memory | none | none |

Only the heaviest processes are sampled.

## How the server keeps samples

- In memory it keeps each resource's last 24 hours. The newest hour is kept raw. Before that it keeps one sample every 5 minutes, the last one in each 5 minutes.
- In PostgreSQL it keeps raw samples for 30 days by default. After that it keeps per-minute rollups that hold each reading's peak and the last counter value. See [PostgreSQL](postgresql.md).

## Fleet figures

The fleet is the nodes and hypervisors. A VM, container or process runs on a host, so its load is already in that host's figures and it is never added again. Every fleet figure combines hosts with one rule (`domain.Usage`):

- **CPU**: the share of all host cores that is busy. Each host's CPU is weighted by the core count from its inventory.
- **Memory**: the share of all host memory in use. Each host is weighted by the installed memory from its inventory.
- **Disk**: the plain mean of each host's root filesystem in use. Agents send a share, not bytes, so there is nothing to weight by.
- A host whose inventory has no core or memory figure is left out of CPU or Memory. If no host has one, CPU and Memory are the plain mean.
- **Network**: each host's rate is the change in its counters between two consecutive samples, divided by the time between them. A counter that went backwards gives no rate. The fleet rate is the sum of the hosts' rates.

| Console metric | Where | Computed from | Bucket |
|---|---|---|---|
| LIVE CPU, LIVE MEMORY, LIVE DISK | Overview tiles | Each online host's latest sample, combined as above. "Busiest" and "fullest" are the highest single host. | none, the latest sample |
| NETWORK RX, NETWORK TX | Overview tiles | Sum over online hosts of each host's rate between its last two samples | none |
| hosts reporting | Overview tiles | Number of online hosts in the figures above | none |
| Host utilization: CPU, Memory, Disk | Overview chart | Each host's samples in the bucket are averaged, then the hosts are combined as above. | 1 minute for the last hour, 5 minutes for 6 or 24 hours |
| Network throughput: RX, TX | Overview chart | Each host's rates within the bucket are averaged, then summed over the hosts. "peak" is the highest RX or TX point in the window and sets the scale. | as above |
| "43 hosts · 1-minute average" | Both charts | Hosts in the newest point (`hosts`), and the bucket | |
| Group sparkline | Infrastructure map | The same series, narrowed to the group's nodes | 1 minute, last hour |
| Fleet trend and forecast | Utilization page | The same series. The forecast is a linear fit over it. | 1 hour, last 24 hours |

Only finished buckets are drawn. The bucket that holds the current time is left out, because early in it only some hosts have reported. A partial bucket's sum of rates reads low, and its weighted means move with whichever hosts are in it. The bucket that starts before the window is left out for the same reason. The newest point is therefore up to one bucket old. The tiles above the chart show the latest samples.

Past the last hour, memory holds one sample per host every 5 minutes. A 5-minute point there is that one sample, not the mean of the 5 minutes.

## One resource

| Console metric | Computed from | Bucket |
|---|---|---|
| Heatmap cell (CPU, Memory, Disk) | The resource's latest sample | none |
| Heatmap cell (Throughput (RX+TX)) | Receive plus transmit, between the resource's last two samples | none |
| Resource Trend: CPU, Memory, Disk | The resource's own samples. **Live** is the in-memory 24 hours. **24h**, **7d** and **30d** read PostgreSQL, using raw samples inside the raw retention and per-minute peaks past it. | Cut to at most 240 points. Each point keeps the highest value in its slice. |
| Resource Trend: Throughput | Receive plus transmit, as the counter change between consecutive points divided by the time between them | as above |
| Uplinks card: Link speed, Link used | The `link_speed_<nic>` and `net_util_<nic>` readings of the latest sample, as the agent measured them. Link used is the busier direction against that NIC's own link, never RX plus TX: a full-duplex link carries each direction at its full speed. A NIC whose agent reported no speed reads as a dash, not 0%. | none |

A VM, container or process has no Disk line, because nothing reads a disk share for it. A process has no Throughput line.

Every figure labelled Throughput (RX+TX) adds the two directions, which is traffic moved and not load against a link. The only figure that is a share of capacity is Link used, on the Uplinks card and in the network view, where each NIC is divided by its own speed. A group has none: its hosts' NICs are on different switch ports, so there is no single link to be a share of.

## Agents older than this server

Production runs agents built as 0.1.0. The version string does not name a commit, so the following is inferred from git history and not confirmed against those binaries:

- Before `e2d99cb` (2026-12-07, first in v0.3.1), `networkRx` and `networkTx` summed every interface except loopback. A byte forwarded to a guest crossed its tap, the bridge, the bond and the NIC, and was counted on each. On those agents, a hypervisor's rate and the fleet throughput read higher than the traffic on the wire, by a factor that grows with guest traffic.
- Before `3035a08` (2026-09-19), iowait counted as idle, so a host blocked on disk read low CPU.
- Before `3ea8e50` (2026-12-14), agents send no `fs_*`, `swap`, `cpu_iowait`, disk or link readings. `disk` is still the root filesystem.

The server combines whatever an agent sends with the same rules. It cannot tell an old reading from a new one.
