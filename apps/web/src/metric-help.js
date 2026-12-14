// What each metric on the console is made of: which resources, which agent
// reading, and how the server combines them. The "?" beside a chart or a row
// of tiles opens the matching entry. docs/metrics.md says the same at length.

const BUCKETS =
  "Each point is one bucket: 1 minute over the last hour, 5 minutes over 6 or 24 hours. Each host's samples in a bucket are averaged first, then the hosts are combined.";
const FINISHED =
  "Only finished buckets are drawn, so the newest point is up to one bucket old. The live tiles show the latest samples.";
const ARCHIVE =
  "Past the last hour the server keeps one sample per host every 5 minutes, so a point there is that sample, not an average.";

export const METRIC_HELP = {
  utilization: {
    title: "How host utilization is computed",
    points: [
      "Source: the agents on nodes and hypervisors. VMs, containers and processes are left out, because their load is already in their host's.",
      "CPU: the share of all host cores that is busy. Each host's CPU is weighted by its core count. The agent counts iowait as busy.",
      "Memory: the share of all host memory in use, MemTotal minus MemAvailable. Each host is weighted by its installed memory.",
      "Disk: the plain mean of each host's root filesystem (/) in use. Other mounts are not in it.",
      "A host whose inventory has not reported its cores or memory is left out of CPU or Memory. With none reported, both are the plain mean.",
      BUCKETS,
      FINISHED,
      ARCHIVE,
    ],
  },
  network: {
    title: "How network throughput is computed",
    points: [
      "Source: the uplink NICs of nodes and hypervisors, the interfaces with hardware behind them. Bridges, bonds, VLANs, taps and veths are left out, so a byte is counted once. A host with no physical NIC counts every interface but loopback.",
      "Each host's rate is the change in its byte counters between two consecutive samples, divided by the time between them.",
      "RX and TX are each host's rates averaged within the bucket, then summed over the hosts: the fleet's total, not one host's.",
      "Peak is the highest RX or TX point in the window and sets the top of the scale.",
      BUCKETS,
      FINISHED,
      ARCHIVE,
    ],
  },
  live: {
    title: "How the live tiles are computed",
    points: [
      "Each tile combines the latest sample of every node and hypervisor whose agent is online. Hosts reporting is how many that is.",
      "LIVE CPU and LIVE MEMORY: the share of all host cores and memory in use, each host weighted by its cores or memory. Busiest is the one host with the highest figure.",
      "LIVE DISK: the plain mean of each host's root filesystem (/) in use. Fullest is the one host with the highest.",
      "NETWORK RX and TX: the sum over hosts of each host's uplink rate between its last two samples.",
    ],
  },
  trend: {
    title: "Where this trend comes from",
    points: [
      "Every line is this resource's own samples. Nothing is combined with other resources.",
      "Node or hypervisor: CPU is the share of all cores busy, iowait included. Memory is MemTotal minus MemAvailable. Disk is the root filesystem (/). Network is receive plus transmit on the uplink NICs.",
      "VM: CPU and Memory are shares of the vCPUs and memory libvirt gave the guest. Network is the guest's interfaces. Disk has no share to show.",
      "Container: CPU is a share of the host's cores, Memory a share of the container's limit, or of the host's memory without one. Network is the container's interfaces.",
      "Process: CPU is a share of the host's cores, Memory its resident memory as a share of the host's. Only the heaviest processes are sampled.",
      "Network is a rate: the change in the byte counters between two samples, divided by the time between them.",
      "Live is the last hour at the agent's interval, 10 seconds by default, and one sample every 5 minutes before that. 24h, 7d and 30d read stored history, with per-minute peaks past the raw retention.",
      "A long window is cut to 240 points. Each keeps the highest value in its slice, so a short spike stays visible.",
    ],
  },
};

// The length of a fleet chart's bucket, as the chart asks the server for it.
export function bucketLabel(minutes) {
  return minutes >= 360 ? "5-minute average" : "1-minute average";
}
