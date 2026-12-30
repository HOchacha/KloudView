// Korean localization for the KloudView web console.
//
// The default language is English. Translation is applied at the single setHTML
// choke point (see ui.js), so every rendered view, modal, and toast is covered
// without touching the individual render functions: the dictionary maps the
// exact visible English text of a DOM text node (or user-facing attribute) to
// its Korean equivalent, and translateFragment rewrites those nodes in place.

const STORAGE_KEY = "kv-lang";

function readStoredLang() {
  try {
    if (typeof localStorage !== "undefined") {
      return localStorage.getItem(STORAGE_KEY) === "ko" ? "ko" : "en";
    }
  } catch {
    // Storage is unavailable (e.g. Node test runner); fall back to English.
  }
  return "en";
}

let lang = readStoredLang();

export function getLang() {
  return lang;
}

export function setLang(value) {
  lang = value === "ko" ? "ko" : "en";
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(STORAGE_KEY, lang);
  } catch {
    // Ignore storage failures; the choice simply will not persist.
  }
  if (typeof document !== "undefined") document.documentElement.lang = lang;
}

// Every time the console shows is written here, so it follows the console's
// language rather than the browser's, and the clock is 24-hour in both.
// A missing or unreadable value reads as "—".
const DATE = { year: "numeric", month: "2-digit", day: "2-digit" };
const CLOCK = { hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
const TIME = { ...CLOCK, second: "2-digit" };

// withLang builds one thing in a language of its own choosing and puts the
// console's back. Nothing is stored and nothing on screen changes.
export function withLang(value, build) {
  const before = lang;
  lang = value === "ko" ? "ko" : "en";
  try {
    return build();
  } finally {
    lang = before;
  }
}

function formatAt(value, options) {
  const at = new Date(value ?? NaN);
  if (value === "" || Number.isNaN(at.getTime())) return "—";
  return at.toLocaleString(lang === "ko" ? "ko-KR" : "en-US", options);
}

export const formatDateTime = (value) => formatAt(value, { ...DATE, ...TIME });
// A time on a document, in the zone the document names. Two people reading one
// report in two places have to read the same time off it.
export const formatDateTimeIn = (value, timeZone) => formatAt(value, { ...DATE, ...TIME, timeZone });
export const formatDate = (value) => formatAt(value, DATE);
export const formatTime = (value) => formatAt(value, TIME);
// Chart axes, where the minute is enough to place a point.
export const formatClock = (value) => formatAt(value, CLOCK);

// A list entry: the time alone when it is today, else the day and the minute.
export function formatWhen(value) {
  const today = new Date().toDateString() === new Date(value ?? NaN).toDateString();
  return formatAt(value, today ? TIME : { month: "numeric", day: "numeric", ...CLOCK });
}

// A length of time, to its two largest units: "23h 2m", "23시간 2분".
export function formatSpan(seconds) {
  const total = Math.floor(Number(seconds));
  if (!Number.isFinite(total) || total < 0) return "—";
  const names = lang === "ko" ? ["일", "시간", "분", "초"] : ["d", "h", "m", "s"];
  const parts = [Math.floor(total / 86400), Math.floor((total % 86400) / 3600), Math.floor((total % 3600) / 60), total % 60];
  const first = parts.findIndex((part) => part > 0);
  if (first < 0) return `0${names[3]}`;
  return parts
    .slice(first, first + 2)
    .map((part, i) => (part ? `${part}${names[first + i]}` : ""))
    .filter(Boolean)
    .join(" ");
}

// Server text that embeds a timestamp (an alert's "last seen …") carries it as
// RFC 3339 in UTC; show it the way every other time on the page is shown.
const RFC3339 = /\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)/g;
export const localTimes = (text) =>
  `${text ?? ""}`.replace(RFC3339, (stamp) => formatDateTime(stamp));

// EN -> KO dictionary. Each key is the exact visible text of one text node or a
// user-facing attribute value, trimmed of surrounding whitespace. Anything not
// present here (hostnames, numbers, IPs, dynamic data) is left untranslated.
// Note: keys use the literal "&" a parsed HTML text node exposes, not "&amp;".
export const ko = {
  // Metric explanations (metric-help.js) and the fleet charts' captions.
  "How is this computed?": "어떻게 계산하나요?",
  "1-minute average": "1분 평균",
  "5-minute average": "5분 평균",
  "How host utilization is computed": "호스트 사용률 계산 방식",
  "How network throughput is computed": "네트워크 처리량 계산 방식",
  "How the live tiles are computed": "실시간 지표 계산 방식",
  "Where this trend comes from": "이 추이의 출처",
  "Each point is one bucket: 1 minute over the last hour, 5 minutes over 6 or 24 hours. Each host's samples in a bucket are averaged first, then the hosts are combined.": "점 하나가 구간 하나입니다. 최근 1시간은 1분, 6시간·24시간은 5분 구간입니다. 구간 안에서 호스트별 표본을 먼저 평균한 뒤 호스트들을 합칩니다.",
  "Only finished buckets are drawn, so the newest point is up to one bucket old. The live tiles show the latest samples.": "끝난 구간만 그리므로 가장 최근 점은 최대 한 구간 전 값입니다. 최신 표본은 실시간 지표 카드에서 볼 수 있습니다.",
  "Past the last hour the server keeps one sample per host every 5 minutes, so a point there is that sample, not an average.": "최근 1시간보다 오래된 구간은 서버가 호스트마다 5분에 표본 하나만 남기므로, 그 점은 평균이 아니라 남은 표본 값입니다.",
  "Source: the agents on nodes and hypervisors. VMs, containers and processes are left out, because their load is already in their host's.": "출처: 노드와 하이퍼바이저의 에이전트. VM·컨테이너·프로세스의 부하는 이미 호스트 값에 들어 있으므로 따로 세지 않습니다.",
  "CPU: the share of all host cores that is busy. Each host's CPU is weighted by its core count. The agent counts iowait as busy.": "CPU: 전체 호스트 코어 중 사용 중인 비율. 호스트마다 코어 수로 가중합니다. 에이전트는 iowait도 사용 중으로 셉니다.",
  "Memory: the share of all host memory in use, MemTotal minus MemAvailable. Each host is weighted by its installed memory.": "메모리: 전체 호스트 메모리 중 사용 중인 비율(MemTotal − MemAvailable). 호스트마다 설치된 메모리 크기로 가중합니다.",
  "Disk: the plain mean of each host's root filesystem (/) in use. Other mounts are not in it.": "디스크: 호스트별 루트 파일시스템(/) 사용률의 단순 평균. 다른 마운트는 포함하지 않습니다.",
  "A host whose inventory has not reported its cores or memory is left out of CPU or Memory. With none reported, both are the plain mean.": "인벤토리에 코어 수나 메모리 크기가 아직 없는 호스트는 CPU나 메모리에서 빠집니다. 어느 호스트도 없으면 둘 다 단순 평균입니다.",
  "Source: the uplink NICs of nodes and hypervisors, the interfaces with hardware behind them. Bridges, bonds, VLANs, taps and veths are left out, so a byte is counted once. A host with no physical NIC counts every interface but loopback.": "출처: 노드와 하이퍼바이저의 업링크 NIC, 곧 실제 하드웨어가 있는 인터페이스. 브리지·본드·VLAN·tap·veth는 빼서 한 바이트를 한 번만 셉니다. 물리 NIC가 없는 호스트는 루프백을 뺀 모든 인터페이스를 셉니다.",
  "Each host's rate is the change in its byte counters between two consecutive samples, divided by the time between them.": "호스트별 속도는 연속한 두 표본 사이 바이트 카운터의 증가량을 그 사이 시간으로 나눈 값입니다.",
  "RX and TX are each host's rates averaged within the bucket, then summed over the hosts: the fleet's total, not one host's.": "수신(RX)과 송신(TX)은 구간 안에서 호스트별 속도를 평균한 뒤 모든 호스트를 더한 값입니다. 호스트 하나가 아니라 전체 합계입니다.",
  "Peak is the highest RX or TX point in the window and sets the top of the scale.": "최대는 기간 안에서 가장 높은 RX 또는 TX 점이며, 눈금의 최댓값이 됩니다.",
  "Each tile combines the latest sample of every node and hypervisor whose agent is online. Hosts reporting is how many that is.": "각 카드는 에이전트가 온라인인 모든 노드와 하이퍼바이저의 최신 표본을 합친 값입니다. 보고 중인 호스트 수가 그 개수입니다.",
  "LIVE CPU and LIVE MEMORY: the share of all host cores and memory in use, each host weighted by its cores or memory. Busiest is the one host with the highest figure.": "실시간 CPU·메모리: 전체 호스트 코어와 메모리 중 사용 중인 비율로, 호스트마다 코어 수나 메모리 크기로 가중합니다. 최고치는 값이 가장 높은 호스트 하나의 값입니다.",
  "LIVE DISK: the plain mean of each host's root filesystem (/) in use. Fullest is the one host with the highest.": "실시간 디스크: 호스트별 루트 파일시스템(/) 사용률의 단순 평균. 최고치는 가장 많이 찬 호스트 하나의 값입니다.",
  "NETWORK RX and TX: the sum over hosts of each host's uplink rate between its last two samples.": "네트워크 수신·송신: 호스트마다 마지막 두 표본 사이의 업링크 속도를 구해 모두 더한 값입니다.",
  "Every line is this resource's own samples. Nothing is combined with other resources.": "모든 선은 이 리소스 자신의 표본입니다. 다른 리소스와 합치지 않습니다.",
  "Node or hypervisor: CPU is the share of all cores busy, iowait included. Memory is MemTotal minus MemAvailable. Disk is the root filesystem (/). Network is receive plus transmit on the uplink NICs.": "노드·하이퍼바이저: CPU는 iowait를 포함해 전체 코어 중 사용 중인 비율, 메모리는 MemTotal − MemAvailable, 디스크는 루트 파일시스템(/), 네트워크는 업링크 NIC의 수신과 송신 합계입니다.",
  "VM: CPU and Memory are shares of the vCPUs and memory libvirt gave the guest. Network is the guest's interfaces. Disk has no share to show.": "VM: CPU와 메모리는 libvirt가 게스트에 준 vCPU와 메모리 대비 비율입니다. 네트워크는 게스트 인터페이스 값입니다. 디스크는 비율로 나타낼 값이 없습니다.",
  "Container: CPU is a share of the host's cores, Memory a share of the container's limit, or of the host's memory without one. Network is the container's interfaces.": "컨테이너: CPU는 호스트 코어 대비, 메모리는 컨테이너 제한 대비(제한이 없으면 호스트 메모리 대비) 비율입니다. 네트워크는 컨테이너 인터페이스 값입니다.",
  "Process: CPU is a share of the host's cores, Memory its resident memory as a share of the host's. Only the heaviest processes are sampled.": "프로세스: CPU는 호스트 코어 대비, 메모리는 상주 메모리의 호스트 메모리 대비 비율입니다. 부하가 큰 프로세스만 표본을 받습니다.",
  "Network is a rate: the change in the byte counters between two samples, divided by the time between them.": "네트워크는 속도입니다. 두 표본 사이 바이트 카운터의 증가량을 그 사이 시간으로 나눈 값입니다.",
  "Live is the last hour at the agent's interval, 10 seconds by default, and one sample every 5 minutes before that. 24h, 7d and 30d read stored history, with per-minute peaks past the raw retention.": "실시간은 최근 1시간을 에이전트 주기(기본 10초)로, 그 이전은 5분에 표본 하나로 보여 줍니다. 24시간·7일·30일은 저장된 기록을 읽으며, 원본 보존 기간이 지난 구간은 분당 최댓값입니다.",
  "A long window is cut to 240 points. Each keeps the highest value in its slice, so a short spike stays visible.": "긴 기간은 240개 점으로 줄입니다. 각 점은 그 구간의 최댓값을 남기므로 짧은 급증도 보입니다.",
  // Inspection exports.
  "Export history": "이력 내보내기",
  "Export config": "설정 내보내기",
  "Import config": "설정 가져오기",
  "Export coverage": "커버리지 내보내기",
  "Export outages": "중단 이력 내보내기",
  "Export agent outages": "에이전트 중단 이력 내보내기",
  "Export alert history": "알림 이력 내보내기",
  "Export agent coverage": "에이전트 커버리지 내보내기",
  "Export alert config": "알림 설정 내보내기",
  "Import alert config": "알림 설정 가져오기",
  "Each time an agent stopped reporting, with when it came back and for how long. Deleted alerts are included.": "에이전트가 보고를 멈춘 때마다 복구 시각과 지속 시간을 함께 기록합니다. 삭제된 알림도 포함됩니다.",
  "Every alert open during the period, with deleted alerts included and marked. Times are to the minute in your time zone.": "기간 중 열려 있던 모든 알림이며, 삭제된 알림도 표시와 함께 포함됩니다. 시각은 사용자 시간대 기준 분 단위입니다.",
  "Download": "다운로드",
  "EXPECTED HOSTS": "예상 호스트",
  "One hostname per line, or separated by commas. An expected host with no agent is listed as missing. Leave empty to list agents only.": "한 줄에 호스트 이름 하나, 또는 쉼표로 구분합니다. 에이전트가 없는 예상 호스트는 누락으로 표시됩니다. 비워 두면 에이전트만 나열합니다.",
  "Rules, silences, inhibitions, notification channels and routes, in one file that Import config reads back.": "규칙, 사일런스, 억제, 알림 채널과 라우트를 설정 가져오기가 다시 읽을 수 있는 파일 하나에 담습니다.",
  "Include channel secrets": "채널 비밀 값 포함",
  "Webhook URLs and header values are credentials. Masked, the file cannot recreate a channel on a new install.": "웹훅 URL과 헤더 값은 자격 증명입니다. 가려진 파일로는 새 설치에서 채널을 다시 만들 수 없습니다.",
  "Only an administrator can include them.": "관리자만 포함할 수 있습니다.",
  "ALERT CONFIG FILE": "알림 설정 파일",
  "Items whose id exists are replaced and new ids are created. Nothing missing from the file is changed or deleted. The whole file is checked before anything is written.": "ID가 이미 있는 항목은 교체하고 새 ID는 생성합니다. 파일에 없는 항목은 바꾸거나 삭제하지 않습니다. 무엇이든 쓰기 전에 파일 전체를 검사합니다.",
  "Check file": "파일 검사",
  "Import": "가져오기",
  "Replace": "교체",
  "Skip": "건너뜀",
  "Unchanged": "변경 없음",
  "Choose a file exported from KloudView.": "KloudView에서 내보낸 파일을 선택하세요.",
  "Choose a start and an end.": "시작과 끝을 선택하세요.",
  "Import complete": "가져오기 완료",
  "The alert config in the file is now in use.": "파일의 알림 설정이 적용되었습니다.",
  "The alert config changed after you checked the file. Nothing was imported.": "파일을 검사한 뒤 알림 설정이 바뀌었습니다. 아무것도 가져오지 않았습니다.",
  "Below is the plan against the config now. Review it, then import again.": "아래는 현재 설정 기준으로 다시 만든 계획입니다. 검토한 뒤 다시 가져오세요.",
  "FROM": "시작",
  "TO": "끝",
  "FORMAT": "형식",
  "CSV (spreadsheet)": "CSV (스프레드시트)",
  "Share of assigned memory": "할당된 메모리 대비",
  "Share of its own cores": "자신의 코어 대비",
  "View the session recording": "세션 녹화 보기",
  "View the task": "작업 보기",
  "Nothing has changed this host since it was declared": "선언 이후 이 호스트를 바꾼 조치가 없습니다",

  "recorded elsewhere": "다른 곳에 기록됨",
  "No timeline entry yet": "아직 타임라인 항목이 없습니다",
  // Shell, navigation, and identity
  KloudView: "KloudView",
  "KloudView — Infrastructure Operations": "KloudView — 인프라 운영",
  Settings: "설정",
  "Platform Administrator": "플랫폼 관리자",
  Administrator: "관리자",
  Operator: "운영자",
  Viewer: "뷰어",
  Approver: "승인자",
  "Search resources…": "리소스 검색…",
  "Search resources": "리소스 검색",
  "Show guests": "게스트 펼치기",
  "Hide guests": "게스트 접기",
  Pages: "페이지",
  "Page number": "페이지 번호",
  "First page": "첫 페이지",
  "Previous page": "이전 페이지",
  "Next page": "다음 페이지",
  "Last page": "마지막 페이지",
  "Open sidebar": "사이드바 열기",
  "Close sidebar": "사이드바 닫기",
  OPERATIONS: "운영",
  RESOURCES: "리소스",
  MANAGEMENT: "관리",
  GOVERNANCE: "거버넌스",
  Systems: "시스템",
  Issues: "문제",
  Actions: "작업",
  Back: "뒤로",
  "Edit profile": "프로필 수정",
  "Change password (optional)": "비밀번호 변경 (선택)",
  USERNAME: "사용자 이름",
  "DISPLAY NAME": "표시 이름",
  PASSWORD: "비밀번호",
  "CONFIRM PASSWORD": "비밀번호 확인",
  "CURRENT PASSWORD": "현재 비밀번호",
  "NEW PASSWORD": "새 비밀번호",
  "CONFIRM NEW PASSWORD": "새 비밀번호 확인",
  "Save changes": "변경 저장",
  "Console settings": "콘솔 설정",
  Logout: "로그아웃",
  Login: "로그인",
  "Signed in": "로그인됨",
  Resources: "리소스",
  Topology: "토폴로지",
  "By location": "위치별",
  "By node": "노드별",
  "By service": "서비스별",
  "Auto-groups": "자동 그룹",
  "Node inventory": "노드 인벤토리",
  Alerts: "알림",
  "Alert delivery": "알림 전달",
  "Remote shell": "원격 접속",
  Automations: "자동화",
  Agents: "에이전트",
  "Task history": "작업 내역",
  Operations: "운영",
  "Audit log": "감사 로그",
  Fullscreen: "전체 화면",
  Unmanaged: "비관리 리소스",
  "People & access": "사용자·권한",
  "User Management": "사용자 관리",
  "Group Management": "그룹 관리",
  "Resource management": "리소스 관리",
  "Unmanaged resources": "비관리 리소스",
  Alerting: "알림 설정",
  "Permission profiles": "권한 프로필",
  "Access areas": "접근 범위",
  Assignments: "권한 부여",
  History: "변경 기록",
  Users: "사용자",
  Teams: "팀",
  Dashboard: "대시보드",
  Utilization: "사용률",
  "Capacity & usage": "용량·사용량",
  Rightsizing: "라이트사이징",
  "Reclaim candidates": "회수 후보",
  "Scale candidates": "증설 후보",
  "Trends & Forecast": "추세·예측",
  "Capacity forecast": "용량 예측",
  "Overall utilization trend": "전체 이용률 추세",
  "Linear projection from recent trend": "최근 추세 기반 선형 예측",
  "No exhaustion projected": "소진 예측 없음",
  "At capacity now": "현재 용량 한계",
  "Not enough history yet for a trend": "추세 분석에 필요한 이력이 부족합니다",
  "Reading the last day back after a restart": "재시작 후 지난 하루 기록을 불러오는 중",
  "Total CPU": "전체 CPU",
  "Total memory": "전체 메모리",
  "Nodes by usage": "사용량별 노드",
  "Group rollup": "그룹 롤업",
  "Groups by throughput": "처리량 기준 그룹",
  "Hosts by throughput": "처리량 기준 호스트",
  "Hosts in": "호스트:",
  "Busiest NIC": "가장 바쁜 NIC",
  "Fullest link": "가장 포화된 링크",
  "Link speed": "링크 속도",
  "Link used": "링크 사용률",
  Guests: "게스트",
  Guest: "게스트",
  "Host itself": "호스트 자체",
  "Busiest guests": "처리량 상위 게스트",
  "Show all hosts": "모든 호스트 보기",
  Uplinks: "업링크",
  "Uplink traffic: what left or reached each machine": "업링크 기준: 각 장비를 실제로 드나든 트래픽",
  "No groups hold a host": "호스트가 속한 그룹 없음",
  "No hosts report network": "네트워크를 보고하는 호스트 없음",
  "No traffic on this host": "이 호스트에 트래픽 없음",
  "This agent reports no per-NIC rates": "이 에이전트는 NIC별 처리량을 보고하지 않습니다",
  "Link used is the busier direction against that NIC's own speed, never RX plus TX. A NIC whose agent reports no speed reads as a dash.":
    "링크 사용률은 수신과 송신 중 더 바쁜 쪽을 그 NIC 자신의 속도로 나눈 값이며, 수신과 송신을 더하지 않습니다. 에이전트가 속도를 보고하지 않는 NIC은 —로 표시됩니다.",
  "Link used is the busier direction against the NIC's own speed, not RX plus TX":
    "링크 사용률은 수신과 송신 중 더 바쁜 쪽을 그 NIC 자신의 속도로 나눈 값이며, 수신과 송신을 더하지 않습니다",
  "No guests on this host": "이 호스트에 게스트 없음",
  "No guest reports network": "네트워크를 보고하는 게스트 없음",
  "Approval-controlled, audited terminal sessions to managed nodes":
    "승인을 거쳐 열리고 전 과정이 기록되는 관리 노드 접속",
  "Reviewable runbooks for infrastructure diagnosis and recovery":
    "검토를 거쳐 실행하는 인프라 진단·복구 절차",
  "Approved operations executed through managed agents":
    "승인 후 에이전트를 통해 실행된 작업",
  "ALL TASKS": "전체 작업",
  "Every request": "요청 전체",
  "Executing now": "실행 중인 작업",
  "AWAITING APPROVAL": "승인 대기",
  "Blocked on review": "검토 대기 중",
  FAILED: "실패",
  "Needs attention": "확인 필요",
  "Installed capacity": "설치 용량",
  Overview: "개요",
  "Active alerts": "활성 알림",
  "Resource facts": "리소스 정보",
  Uplinks: "업링크",
  "Share of all cores": "전체 코어 대비",
  "Share of installed memory": "설치 메모리 대비",
  "Share of disk capacity": "디스크 용량 대비",
  "No output recorded": "기록된 출력 없음",
  "No step operations recorded": "기록된 단계 작업이 없습니다",
  Copy: "복사",
  Copied: "복사됨",
  "STEPS EXECUTED": "실행된 단계",
  "No alert matches this filter": "조건에 맞는 알림이 없습니다",
  "No incident matches this filter": "조건에 맞는 장애가 없습니다",
  Evaluate: "확인",
  "Run the check to see the decision.": "확인을 누르면 판정 결과가 표시됩니다.",
  ACTION: "동작",
  "SCOPE PATH": "범위 경로",
  Allowed: "허용",
  Denied: "거부",
  "Evaluation failed": "판정 실패",
  "Open node": "노드 열기",
  "Agent unavailable": "에이전트 없음",
  "This agent is no longer registered.": "이 에이전트는 더 이상 등록되어 있지 않습니다.",
  Live: "실시간",
  "Workloads by usage": "사용량별 워크로드",
  "Filter workloads…": "워크로드 검색",
  "No workload matches the current filters": "조건에 맞는 워크로드가 없습니다",
  "No limit": "제한 없음",
  COLLECTION: "수집 항목",
  "Running on this host": "이 호스트에서 실행 중",
  "No target available": "대상이 없습니다",
  "No agent is connected to open a session on":
    "세션을 열 수 있는 연결된 에이전트가 없습니다",
  "Filter services…": "서비스 검색",
  "No service matches the current filters": "조건에 맞는 서비스가 없습니다",
  Inactive: "비활성",
  "Issue a token, then run the command it produces on the target host.":
    "토큰을 발급한 뒤, 나온 명령을 대상 호스트에서 실행하세요.",
  "Shown once. A bound token is refused from any other host and expires whether or not it is used.":
    "한 번만 표시됩니다. 제한을 건 토큰은 다른 호스트에서 거부되며, 사용 여부와 무관하게 만료됩니다.",
  "Reconnects after a reboot without a new token.":
    "재부팅 후에도 새 토큰 없이 다시 연결합니다.",
  "The installer grants only the group each enabled collection needs.":
    "설치 스크립트는 선택한 수집 항목에 필요한 그룹만 부여합니다.",
  "Verifies the checksum, installs the service, and enrols. Run before the token expires.":
    "체크섬을 검증하고 서비스로 등록한 뒤 연결합니다. 토큰 만료 전에 실행하세요.",
  "ONE-LINE INSTALL": "한 줄 설치",
  "Reads the system journal and /var/log. Needs the systemd-journal and adm groups.":
    "시스템 저널과 /var/log를 읽습니다. systemd-journal·adm 그룹이 필요합니다.",
  "Discovers containers and reads their cgroup usage. Needs the container runtime group.":
    "컨테이너를 탐지하고 cgroup 사용량을 읽습니다. 컨테이너 런타임 그룹이 필요합니다.",
  "Offers approval-gated shell sessions on this host. Off unless chosen, and only over https.":
    "이 호스트에서 승인 기반 셸 세션을 제공합니다. 선택해야 켜지며, https에서만 켤 수 있습니다.",
  "Remote shell and automatic updates need https. This console is served over plain http, where anyone on the network path could send a host commands or a binary, so the installer leaves both off.":
    "원격 접속과 자동 업데이트에는 https가 필요합니다. 이 콘솔은 암호화되지 않은 http로 제공되어 네트워크 경로상의 누구나 호스트에 명령이나 바이너리를 보낼 수 있으므로, 설치 스크립트는 둘 다 끈 채로 설치합니다.",
  "Attach resource": "리소스 연결",
  "Detach resource": "리소스 연결 해제",
  Attach: "연결",
  Detach: "연결 해제",
  "Nothing to attach": "연결할 리소스가 없습니다",
  "Every unmanaged resource below this one is already attached":
    "하위에 해당하는 비관리 리소스가 모두 이미 연결되어 있습니다",
  "Links a manually registered resource to this host so it appears under its sub-resources and inherits scope through the link.":
    "직접 등록한 리소스를 이 호스트에 연결해 하위 리소스로 보이게 하고, 연결을 통해 범위를 상속합니다.",
  "Only resources below this one in the hierarchy are offered: node > vm > container > process.":
    "계층상 이 리소스보다 아래인 것만 제시됩니다: 노드 > VM > 컨테이너 > 프로세스.",
  "Agent-managed resources are attached by their own inventory and are not listed here.":
    "에이전트가 관리하는 리소스는 자체 인벤토리로 연결되므로 여기에 나오지 않습니다.",
  "hosts and runs are ownership; contains is grouping; depends_on records a dependency without ownership, so it does not propagate scope.":
    "hosts·runs는 소유, contains는 묶음, depends_on은 소유 없는 의존 관계라 범위를 전파하지 않습니다.",
  "This resource type does not report usage yet":
    "이 리소스 유형은 아직 사용량을 보고하지 않습니다",
  "Memory used": "사용 메모리",
  Limit: "제한",
  Workload: "워크로드",
  "Live stream": "실시간 스트림",
  "Logins and kernel activity stream in as they happen; everything else waits on the node for a read":
    "로그인과 커널 활동은 발생 즉시 올라오고, 나머지는 노드에 남아 조회로 확인합니다",
  "Live": "실시간",
  "alerts selected": "건 알림 선택됨",
  "resources": "개 리소스",
  "Declare one incident": "하나의 장애로 선언",
  "Declare incident": "장애 선언",
  "no longer running": "더 이상 실행 중이 아님",
  "not sampled": "건은 수집 대상 아님",
  "Containers and VMs are always measured.": "컨테이너와 VM은 항상 측정됩니다.",
  "Closed": "종료",
  "commands sent": "개 명령 전송",
  "A full-screen program has the terminal — click the screen to use it": "전체 화면 프로그램이 터미널을 쓰는 중입니다 — 화면을 클릭해 조작하세요",
  "lines selected": "줄 선택됨",
  "Attach to incident": "장애에 첨부",
  "Clear": "선택 해제",
  "Declare an incident to attach them to": "첨부하려면 장애를 먼저 선언하세요",
  "WHY THIS MATTERS": "왜 중요한가",
  "What these lines show": "이 줄들이 보여주는 것",
  "Attach": "첨부",
  "Attached": "첨부됨",
  "The node answered, but the output is no longer held. Read again.": "노드는 답했지만 결과가 더 이상 보관되지 않습니다. 다시 조회하세요.",
  "from containers": "컨테이너에서",
  "Logins and kernel activity stream here. In the same window the node logged": "로그인과 커널 활동만 여기로 옵니다. 같은 창에 이 노드가 기록한 것은",
  "from this host": "이 호스트에서",
  "from its containers": "이 노드의 컨테이너에서",
  "read either from the node.": "— 어느 쪽이든 노드에서 조회하세요.",
  "Read from node": "노드에서 조회",
  "No access or kernel activity in this window.": "이 창에 접속·커널 활동이 없습니다.",
  "This host": "이 호스트",
  "Logins and sudo": "로그인·sudo",
  "Everything": "전부",
  "Any severity": "모든 심각도",
  "Errors": "오류",
  "Warnings and worse": "경고 이상",
  "Below warning": "경고 미만",
  "Notice": "알림(notice)",
  "Info": "정보(info)",
  "Debug": "디버그",
  "System, login, and kernel activity streams in as it happens; a journal read reaches further back":
    "시스템·로그인·커널 활동이 발생 즉시 들어오며, 더 이전 구간은 저널 조회로 확인합니다",
  "Nothing has been logged in this window.": "이 구간에 기록된 로그가 없습니다.",
  "No system activity in this window.": "이 구간에 시스템 활동이 없습니다.",
  "No login or sudo activity in this window.":
    "이 구간에 로그인·sudo 활동이 없습니다.",
  "No kernel activity in this window.": "이 구간에 커널 활동이 없습니다.",
  "Streamed as they happen": "발생 즉시 수집",
  "Error and worse": "오류 이상",
  "All nodes": "전체 노드",
  "Last hour": "최근 1시간",
  Unit: "유닛",
  Terminated: "종료됨",
  "Read-only": "읽기 전용",
  "No samples retained for this window": "이 구간에 보관된 표본이 없습니다",
  "Not enough samples yet": "표본이 아직 부족합니다",
  "This process is not among the ones sampled for a trend": "이 프로세스는 추세 수집 대상이 아닙니다",
  "Only the heaviest by CPU and by memory are measured each tick.": "매 주기마다 CPU와 메모리가 가장 무거운 것만 측정합니다.",
  "Sampled, but not long enough yet for a line": "수집 중이지만 선을 그리기엔 아직 짧습니다",
  "See the container's trend": "컨테이너 추세 보기",
  "See the host's trend": "호스트 추세 보기",
  "Running now": "현재 실행 중",
  "THREADS": "스레드",
  "Show VMs, containers, and processes that stopped being reported":
    "보고가 끊긴 VM·컨테이너·프로세스 보기",
  "Linked alerts": "연결된 알림",
  "No alert was linked to this incident": "이 장애에 연결된 알림이 없습니다",
  "Affected resources": "영향받는 리소스",
  "Edit incident": "장애 수정",
  "Save incident": "장애 저장",
  "AFFECTED RESOURCES": "영향받는 리소스",
  "RELATED ALERTS": "관련 알림",
  "No open alerts": "열린 알림 없음",
  "Filter users…": "사용자 검색",
  "HIERARCHY PATHS": "계층 경로",
  "DYNAMIC SELECTOR": "동적 선택 조건",
  "Resources carrying every tag join this group automatically.":
    "모든 태그를 가진 리소스가 이 그룹에 자동으로 포함됩니다.",
  "Only resources carrying every tag are evaluated. Leave empty to match the whole scope.":
    "모든 태그를 가진 리소스만 평가합니다. 비워 두면 범위 전체가 대상입니다.",
  Add: "추가",
  "Custom…": "직접 입력…",
  "A local account or a team.": "로컬 계정 또는 팀.",
  "Select none to compare alerts on the same resource only.":
    "선택하지 않으면 같은 리소스의 알림만 비교합니다.",
  "Only used by the service operations.": "서비스 작업에서만 사용합니다.",
  OFFLINE: "연결 끊김",
  "Waiting for the first update": "첫 갱신 대기 중",
  LIVE: "실시간",
  Theme: "테마",
  Language: "언어",
  "Page not found": "페이지를 찾을 수 없음",
  "This view is unavailable": "이 화면을 사용할 수 없습니다",
  "This view is unavailable. Use the sidebar to navigate.": "이 화면을 사용할 수 없습니다. 사이드바에서 이동하세요.",
  "No nodes": "노드 없음",
  "No groups": "그룹 없음",
  "No users": "사용자 없음",
  "No teams": "팀 없음",
  "(deleted)": "(삭제됨)",
  "Needs another approver": "다른 승인자 필요",
  "Separation of duties: a different user must approve your own request": "직무 분리: 본인 요청은 다른 사용자가 승인해야 합니다",
  "No line matches the current filter": "현재 필터와 일치하는 줄이 없습니다",
  "● Evaluation failed": "● 판정 실패",
  fired: "발생",
  shell: "셸",
  job: "작업",
  "Inspect resource": "리소스 살펴보기",
  Select: "선택",
  "Show only critical resources": "심각한 리소스만 표시",
  "Toggle children": "하위 항목 펼치기/접기",
  "CPU saturation": "CPU 포화",
  "Core service down": "핵심 서비스 중단",
  "VM crashed": "VM 크래시",
  "Platform Team": "플랫폼 팀",
  "Owns platform services": "플랫폼 서비스 담당",
  "Change ticket or incident": "변경 티켓 또는 장애",
  "Filter resources…": "리소스 검색",
  "Filter alerts…": "알림 검색",
  "Incident declared": "장애 선언됨",
  "Click a row to inspect": "행을 클릭하면 상세를 볼 수 있습니다",
  "No timeline entry yet": "아직 타임라인 기록이 없습니다",
  "No resource linked to this incident": "이 장애에 연결된 리소스가 없습니다",
  "Network (RX rate)": "네트워크 (수신 처리량)",
  "Network (TX rate)": "네트워크 (송신 처리량)",
  "Applies to": "적용 대상",
  "FIRES WHEN THE VALUE IS": "값이 이 조건이면 발동",
  "FOR AT LEAST": "최소 지속 시간",
  "How long the condition must hold before the alert fires, such as 30s, 5m, or 1h.":
    "알림이 발동하기 전에 조건이 유지돼야 하는 시간. 예: 30s, 5m, 1h.",
  "> above": "> 초과",
  "≥ at or above": "≥ 이상",
  "< below": "< 미만",
  "≤ at or below": "≤ 이하",
  "Δ rose by more than": "Δ 증가량 초과",
  Comparison: "비교",
  Threshold: "기준값",
  "Enter a threshold to see when this rule fires.": "기준값을 입력하면 이 규칙이 언제 발동하는지 표시됩니다.",
  "Share of all cores, averaged over the sample.":
    "표본 구간 평균, 전체 코어 대비 사용률.",
  "Share of installed memory in use.": "설치된 메모리 대비 사용률.",
  "Share of the root filesystem in use.": "루트 파일시스템 대비 사용률.",
  "Inbound throughput on the node's physical NICs.":
    "노드 물리 NIC로 들어오는 초당 처리량.",
  "Outbound throughput on the node's physical NICs.":
    "노드 물리 NIC에서 나가는 초당 처리량.",
  // Alert rule readings: labels and hints come from the server's metric catalog.
  Swap: "스왑",
  "Share of swap in use. A host without swap reports nothing.": "스왑 사용률. 스왑이 없는 호스트는 값을 보내지 않습니다.",
  "CPU iowait": "CPU iowait",
  "Share of CPU time spent waiting on disk I/O.": "디스크 I/O를 기다리며 보낸 CPU 시간 비율.",
  "Fullest filesystem": "가장 찬 파일시스템",
  "The fullest local mount, so one rule covers every mount on the node.":
    "가장 많이 찬 로컬 마운트. 규칙 하나로 노드의 모든 마운트를 감시합니다.",
  "Fullest inode table": "가장 찬 inode",
  "Inodes used on the local mount that has used the most.": "inode를 가장 많이 쓴 로컬 마운트의 inode 사용률.",
  "Busiest disk": "가장 바쁜 디스크",
  "Share of time the busiest physical disk was busy.": "가장 바쁜 물리 디스크가 I/O로 바빴던 시간 비율.",
  "NFS mounts not responding": "응답 없는 NFS 마운트",
  "NFS mounts that did not answer within 2 seconds.": "2초 안에 응답하지 않은 NFS 마운트 수.",
  "NICs without link": "링크 끊긴 NIC",
  "Physical NICs that have no carrier.": "carrier가 없는 물리 NIC 수.",
  "Clock synchronized": "시각 동기화",
  "1 while the kernel clock is synchronized, 0 when it is not. Fire on below 1.":
    "커널 시계가 동기화돼 있으면 1, 아니면 0. 1 미만일 때 발동하도록 설정하세요.",
  "Clock error bound (ms)": "시각 오차 상한 (ms)",
  "The kernel's upper bound on clock error, not the error itself.": "커널이 보고하는 시각 오차의 상한. 실제 오차가 아닙니다.",
  "OOM kills": "OOM 종료",
  "Journal: emergency": "저널: 긴급",
  "Journal: alert": "저널: 경보",
  "Journal: critical": "저널: 치명",
  "Journal: error": "저널: 오류",
  "Journal: warning": "저널: 경고",
  "Journal: notice": "저널: 알림",
  "Journal: info": "저널: 정보",
  "Journal: debug": "저널: 디버그",
  "Failed logins": "로그인 실패",
  "Kernel I/O errors": "커널 I/O 오류",
  "Entries the node's own journal logged at this priority within the rule's duration. Container output is not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.":
    "규칙의 지속 시간 동안 노드 자체 저널에 이 우선순위로 기록된 항목 수. 컨테이너 출력은 세지 않습니다. 수는 분 단위로 보관하므로 지속 시간보다 최대 1분 더 이전까지 셀 수 있습니다.",
  "Failed SSH passwords and failed sudo, su and login authentications within the rule's duration, read from the lines the node streams. Any local user can write such a line with logger, so a count is a lead, not proof. Lines the agent's rate cap dropped are not counted. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.":
    "규칙의 지속 시간 동안 실패한 SSH 비밀번호와 sudo, su, login 인증 횟수. 노드가 보내는 줄에서 셉니다. 로컬 사용자 누구나 logger로 이런 줄을 남길 수 있으니 이 수는 증거가 아니라 단서입니다. 에이전트의 전송 한도에 걸려 버려진 줄은 세지 않습니다. 수는 분 단위로 보관하므로 지속 시간보다 최대 1분 더 이전까지 셀 수 있습니다.",
  "Kernel lines reporting an I/O error within the rule's duration. Counts are kept by the minute, so a count can reach up to a minute further back than the duration.": "규칙의 지속 시간 동안 I/O 오류를 알린 커널 줄 수. 수는 분 단위로 보관하므로 지속 시간보다 최대 1분 더 이전까지 셀 수 있습니다.",
  "Times the kernel killed something in this container since it started. Rose by more than 0 means it happened again.":
    "컨테이너 시작 이후 커널이 이 컨테이너의 프로세스를 종료한 횟수. 증가량이 0 초과면 다시 일어났다는 뜻입니다.",
  "CPU throttled (µs)": "CPU 제한 (µs)",
  "Microseconds the kernel held this container off the CPU for exceeding its quota.":
    "할당량을 넘어 커널이 이 컨테이너의 CPU 사용을 막은 시간(마이크로초).",
  "CPU throttled (periods)": "CPU 제한 (구간 수)",
  "Periods in which this container was held off the CPU.": "이 컨테이너의 CPU 사용이 막힌 구간 수.",
  "Filesystem used, per mount": "마운트별 파일시스템 사용률",
  "Share of one mount in use. / is fs_root and /var/lib/mysql is fs_var_lib_mysql.":
    "마운트 하나의 사용률. /는 fs_root, /var/lib/mysql은 fs_var_lib_mysql입니다.",
  "Inodes used, per mount": "마운트별 inode 사용률",
  "Share of one mount's inodes in use, named like fs_.": "마운트 하나의 inode 사용률. 이름은 fs_와 같은 규칙입니다.",
  "NFS used, per mount": "마운트별 NFS 사용률",
  "Share of one NFS mount in use, named like fs_.": "NFS 마운트 하나의 사용률. 이름은 fs_와 같은 규칙입니다.",
  "Ping loss, per target": "대상별 핑 손실",
  "Share of 5 ICMP echoes that got no reply, sent every minute to the rule's probe target, such as ping_loss_core1. A target that answers nothing reads 100. No reading while the node refuses the agent ICMP.":
    "1분마다 규칙의 프로브 대상에 보낸 ICMP 에코 5개 중 응답이 없던 비율. 예: ping_loss_core1. 전혀 응답하지 않는 대상은 100입니다. 노드가 에이전트의 ICMP를 막는 동안은 값이 없습니다.",
  "Ping round trip, per target": "대상별 핑 왕복 시간",
  "Mean reply time of the echoes that came back, in milliseconds, such as ping_rtt_core1. No reading when none came back.":
    "돌아온 에코의 평균 응답 시간(밀리초). 예: ping_rtt_core1. 하나도 돌아오지 않으면 값이 없습니다.",
  "PROBE ADDRESS": "프로브 주소",
  "The IPv4 address to ping, such as 10.0.0.1. Every rule on this target name must give the same address. ping_loss_gw and ping_rtt_gw ping the node's default gateway and take no address. Hostnames and IPv6 are not pinged.":
    "핑을 보낼 IPv4 주소입니다. 예: 10.0.0.1. 같은 대상 이름을 쓰는 규칙은 모두 같은 주소여야 합니다. ping_loss_gw와 ping_rtt_gw는 노드의 기본 게이트웨이로 핑을 보내며 주소를 받지 않습니다. 호스트 이름과 IPv6에는 핑을 보내지 않습니다.",
  "Disk busy, per disk": "디스크별 사용 시간",
  "Share of time one physical disk was busy, such as disk_util_sda.": "물리 디스크 하나가 바빴던 시간 비율. 예: disk_util_sda.",
  "NIC link, per NIC": "NIC별 링크",
  "1 while the NIC has carrier, 0 when it does not, such as link_eth0.": "NIC에 carrier가 있으면 1, 없으면 0. 예: link_eth0.",
  "NIC errors, per NIC": "NIC별 오류",
  "Errors per second since the previous sample. Over 0 means they are rising.":
    "직전 샘플 이후 초당 오류 수. 0 초과면 늘고 있다는 뜻입니다.",
  "NIC CRC errors, per NIC": "NIC별 CRC 오류",
  "Received frames with a bad checksum per second since the previous sample, a sign of a bad cable or port. Over 0 means they are rising.":
    "직전 샘플 이후 초당 체크섬이 틀린 수신 프레임 수. 케이블이나 포트 불량의 신호입니다. 0 초과면 늘고 있다는 뜻입니다.",
  "NIC drops, per NIC": "NIC별 드롭",
  "Dropped packets per second since the previous sample. Over 0 means they are rising.":
    "직전 샘플 이후 초당 버린 패킷 수. 0 초과면 늘고 있다는 뜻입니다.",
  "Link speed, per NIC": "NIC별 링크 속도",
  "One physical NIC's negotiated link speed in bytes per second, such as link_speed_eth0. 1 Gb/s reads as 125000000. No reading while the NIC has no carrier or its driver reports no speed.":
    "물리 NIC 하나가 협상한 링크 속도(초당 바이트). 예: link_speed_eth0. 1 Gb/s는 125000000으로 표시됩니다. 캐리어가 없거나 드라이버가 속도를 알려주지 않으면 보고하지 않습니다.",
  "Link utilization, per NIC": "NIC별 링크 사용률",
  "The busier direction's share of one physical NIC's link speed, such as net_util_eth0. Receive and transmit are not added: a full-duplex link carries each at its full speed, so adding them would read a half-loaded port as saturated. No reading while the NIC has no carrier or its driver reports no speed.":
    "물리 NIC 하나의 링크 속도 대비, 수신과 송신 중 더 바쁜 쪽의 비율. 예: net_util_eth0. 수신과 송신을 더하지 않습니다. 전이중 링크는 양방향 각각을 최대 속도로 전달하므로, 둘을 더하면 절반만 쓰는 포트가 포화로 보입니다. 캐리어가 없거나 드라이버가 속도를 알려주지 않으면 보고하지 않습니다.",
  "Inbound throughput, per NIC": "NIC별 수신 처리량",
  "Inbound throughput on one physical NIC, such as net_rx_eth0.": "물리 NIC 하나로 들어오는 초당 처리량. 예: net_rx_eth0.",
  "Outbound throughput, per NIC": "NIC별 송신 처리량",
  "Outbound throughput on one physical NIC, such as net_tx_eth0.": "물리 NIC 하나에서 나가는 초당 처리량. 예: net_tx_eth0.",
  "Another reading…": "다른 지표…",
  "A reading a node sends, such as fs_root or link_eth0.": "노드가 보내는 지표 이름. 예: fs_root, link_eth0.",
  "Timeline entry": "타임라인 항목",
  "View entry": "항목 보기",
  Recorded: "기록 시각",
  Entry: "항목 ID",
  MESSAGE: "메시지",
  DETAILS: "세부 정보",
  Nodes: "노드",
  "Trends & forecast": "추세·예측",
  "Receive / transmit": "수신 / 송신",
  "Lines show the last hour": "선은 최근 1시간 추이입니다",
  "Where this runs is not known": "실행 위치를 알 수 없습니다",
  Size: "크기",
  Model: "모델",
  State: "상태",
  Device: "장치",
  Interface: "인터페이스",
  Addresses: "주소",
  MTU: "MTU",
  Runtime: "런타임",
  PID: "PID",
  RSS: "RSS",
  Sub: "세부",
  "ENROLLMENT TOKEN": "등록 토큰",
  "Valid 1 minute": "1분간 유효",
  "Valid 5 minutes": "5분간 유효",
  "Valid 15 minutes": "15분간 유효",
  "Valid 1 hour": "1시간 유효",
  "Bind to hostname (optional)": "호스트명 제한 (선택)",
  "Bind to CIDR (optional)": "대역 제한 (선택)",
  "Issue token": "토큰 발급",
  "Required to change your own password.": "본인 비밀번호를 변경하려면 필요합니다.",
  "Enter your current password to change it": "현재 비밀번호를 입력하세요",
  "New password and confirmation do not match": "새 비밀번호와 확인이 일치하지 않습니다",
  "current password is incorrect": "현재 비밀번호가 올바르지 않습니다",
  ACCOUNTS: "계정",
  "Local accounts": "로컬 계정",
  DISABLED: "비활성",
  "Can sign in": "로그인 가능",
  "Sign-in blocked": "로그인 차단됨",
  TEAMS: "팀",
  "Groupings for bindings": "권한 부여용 그룹",
  "What is this?": "이건 무엇인가요?",
  "Unmanaged resource": "비관리 리소스",
  "Node group": "노드 그룹",
  "Alert rule": "알림 규칙",
  "Silence window": "무음 창",
  Incident: "장애",
  Account: "계정",
  Role: "역할",
  "Role binding": "역할 바인딩",
  Runbook: "런북",
  "Agent task": "에이전트 작업",
  "Terminal session": "터미널 세션",
  "Notification channel": "알림 채널",
  "Notification route": "알림 경로",
  "Inhibition policy": "중복 알림 차단 규칙",
  "For hosts and services no agent reports on. An agent-managed resource is created automatically and cannot be deleted here.":
    "에이전트가 보고하지 않는 호스트·서비스를 위한 항목입니다. 에이전트가 관리하는 리소스는 자동 생성되며 여기서 삭제할 수 없습니다.",
  "Type places it in the hierarchy: node > vm > container > process.":
    "유형이 계층 위치를 정합니다: 노드 > VM > 컨테이너 > 프로세스.",
  "Health is what the console shows until a metric or alert says otherwise.":
    "상태는 메트릭이나 알림이 갱신하기 전까지 콘솔에 표시되는 값입니다.",
  "Tags drive dynamic group membership and alert rule selectors. Use key=value pairs separated by commas.":
    "태그는 동적 그룹 편입과 알림 규칙 조건에 사용됩니다. key=value를 쉼표로 구분해 입력하세요.",
  "Groups aggregate health and capacity, and a group's path is the scope a role binding can be limited to.":
    "그룹은 상태와 용량을 집계하며, 그룹 경로는 역할 바인딩을 제한하는 범위가 됩니다.",
  "Type is what the group means: rack, cluster, service, or zone. The infrastructure map groups by it.":
    "유형은 그룹의 의미입니다: 랙·클러스터·서비스·존. 인프라 맵이 이 값으로 묶습니다.",
  "Path is the hierarchy position, such as production/dc-1/rack-08. Scopes match on it by prefix.":
    "경로는 계층 위치입니다(예: production/dc-1/rack-08). 범위는 접두사로 일치시킵니다.",
  "Static membership is chosen by hand; dynamic membership follows the tag selector and updates itself.":
    "정적 멤버십은 직접 선택하고, 동적 멤버십은 태그 조건을 따라 자동으로 갱신됩니다.",
  "An alert is raised only after the condition holds continuously for the duration.":
    "조건이 지속 시간 동안 계속 유지될 때만 알림이 발생합니다.",
  "CPU, memory, and disk are percentages of capacity. The network metrics are a byte rate; pick the unit beside the threshold.":
    "CPU·메모리·디스크는 용량 대비 백분율입니다. 네트워크는 초당 바이트이며 임계값 옆에서 단위를 고르세요.",
  "A service rule watches systemd units on nodes. Active and reloading are healthy; failed, stopped, restarting, and missing units are not. Nodes whose agent is offline are not evaluated.":
    "서비스 규칙은 노드의 systemd 유닛을 감시합니다. active와 reloading은 정상이고, 실패·중지·재시작 중이거나 없는 유닛은 비정상입니다. 에이전트가 오프라인인 노드는 평가하지 않습니다.",
  "Scope limits the rule to a hierarchy path; the tag selector narrows it further to resources carrying every tag.":
    "범위는 규칙을 계층 경로로 한정하고, 태그 조건은 모든 태그를 가진 리소스로 더 좁힙니다.",
  "Editing, disabling, or deleting a rule resolves the alerts it raised and restarts its duration.":
    "규칙을 수정·비활성·삭제하면 그 규칙이 만든 알림이 해결되고 지속 시간이 초기화됩니다.",
  "Install by hand instead": "직접 설치하기",
  "1 · ENROLLMENT TOKEN": "1 · 등록 토큰",
  "ONE-SHOT INSTALL": "한 번에 설치",
  "This server is reachable over plain HTTP, so the installer is downloaded and read before it runs rather than piped into a shell. Serve the console over HTTPS to use the one-line form.":
    "이 서버는 평문 HTTP로 접근되므로, 설치 스크립트를 셸로 바로 넘기지 않고 내려받아 확인한 뒤 실행합니다. HTTPS로 서비스하면 한 줄 형태를 사용할 수 있습니다.",
  Done: "완료",
  SESSIONS: "세션",
  CLOSED: "종료됨",
  RUNBOOKS: "런북",
  "Requested in total": "총 요청",
  "Open right now": "현재 열림",
  "Ended, recording kept": "종료됨, 녹화 보관",
  "Defined procedures": "정의된 절차",
  "Completed runs": "완료된 실행",
  "Filter by target, requester, or reason…": "대상·요청자·사유 검색",
  "No sessions requested": "요청된 세션이 없습니다",
  "+ Add user": "+ 사용자 추가",
  "+ Add team": "+ 팀 추가",
  "+ Auto-group by label": "+ 라벨로 자동 그룹",
  Accounts: "계정",
  Username: "사용자 이름",
  "Display name": "표시 이름",
  "Manage local accounts and access status": "로컬 계정과 접근 상태를 관리합니다",
  "Group users for ownership and organization": "담당과 조직 구분을 위해 사용자를 묶습니다",
  "Connection health, versions, capabilities, and reported hardware":
    "연결 상태, 버전, 기능, 보고된 하드웨어",
  "Capacity-aware usage, headroom, and idle or saturated nodes":
    "용량 기준 사용률과 여유, 유휴·포화 노드",
  "Manually catalogued resources without an installed agent":
    "에이전트 없이 직접 등록한 리소스",
  "Real-time health, capacity, and alerts across your infrastructure":
    "인프라 전체의 실시간 상태·용량·알림",
  "All resources healthy · no active alerts": "모든 리소스 정상 · 활성 알림 없음",
  "Live telemetry": "실시간 수집",
  "TOTAL CPU": "전체 CPU",
  "TOTAL MEMORY": "전체 메모리",
  "CPU HEADROOM": "CPU 여유",
  IDLE: "유휴",
  SATURATED: "포화",
  "cores available": "코어 사용 가능",
  "under 10% used": "사용률 10% 미만",
  "over 85% used": "사용률 85% 초과",
  "Cores used": "사용 코어",
  Cores: "코어",
  "Avg CPU": "평균 CPU",
  "Avg Mem": "평균 메모리",
  Reclaimable: "회수 가능",
  "No sustained-saturated nodes": "지속 포화 노드 없음",
  Now: "현재",
  Trend: "추세",
  "In 30 days": "30일 후",
  Relation: "관계",
  All: "전체",
  "No active session — request one and get it approved to open a shell.":
    "활성 세션이 없습니다 — 세션을 요청하고 승인받으면 셸이 열립니다.",
  "No resources match the current filters": "조건에 맞는 리소스가 없습니다",
  "Record of every change across the API, agents, approvals, and terminals":
    "API·에이전트·승인·터미널의 모든 변경 기록",
  "Filter by name, type, or id…": "이름·유형·ID로 검색…",
  Rack: "랙",
  Label: "라벨",
  Service: "서비스",
  Zone: "존",
  CONTAINER: "컨테이너",
  PROCESS: "프로세스",
  "> 2 years": "2년 이상",
  "< 1 day": "1일 미만",
  "NETWORK RX": "네트워크 수신",
  "NETWORK TX": "네트워크 송신",
  "STATE AT THIS MOMENT": "이 시점의 상태",
  "No metric sample covers this moment": "이 시점을 포함하는 메트릭 표본이 없습니다",
  "Loading…": "불러오는 중…",
  "Loading processes…": "프로세스 불러오는 중…",
  Offset: "시간차",
  Memory: "메모리",
  "Add user": "사용자 추가",
  "Edit user": "사용자 수정",
  "Add team": "팀 추가",
  "Create group": "그룹 생성",
  "Create groups": "그룹 생성",
  "Auto-group by label": "라벨로 자동 그룹",
  "Create a dynamic group for each distinct value of a label. Matching resources — including nodes added later — are grouped automatically.":
    "라벨 값마다 동적 그룹을 만듭니다. 나중에 추가되는 노드를 포함해 해당하는 리소스가 자동으로 묶입니다.",
  LABEL: "라벨",
  MEMBERS: "구성원",
  "No role (assign later)": "역할 없음 (나중에 지정)",
  "Matching alerts are suppressed for the window; the underlying condition is still evaluated.":
    "이 기간 동안 해당 알림은 전송되지 않습니다. 조건 평가 자체는 계속됩니다.",
  "Existing matching alerts move to silenced when the window opens.":
    "기간이 시작되면 해당하는 기존 알림이 무음 상태로 바뀝니다.",
  "Scope and tag selector decide what matches. Leave the selector empty to cover the whole scope.":
    "범위와 태그 조건이 대상을 정합니다. 조건을 비우면 범위 전체가 대상입니다.",
  "Declare one when something needs coordinated response; the timeline records every change with its author.":
    "협업 대응이 필요할 때 선언합니다. 타임라인에 모든 변경이 담당자와 함께 기록됩니다.",
  "An incident needs at least one resource or alert. Resources of linked alerts are added automatically.":
    "장애에는 리소스나 알림이 최소 하나 필요합니다. 연결한 알림의 리소스는 자동으로 포함됩니다.",
  "The commander is the person accountable for the response, not necessarily the one who declared it.":
    "지휘자는 대응을 책임지는 사람이며, 선언한 사람과 같을 필요는 없습니다.",
  "A runbook is an ordered list of agent operations run against one target node.":
    "런북은 대상 노드 하나에 순서대로 실행되는 에이전트 작업 목록입니다.",
  "Risk decides whether an execution needs a second person's approval before it runs.":
    "위험도가 실행 전 다른 사람의 승인이 필요한지를 결정합니다.",
  "Only operations on the agent's allowlist execute, whatever the runbook asks for.":
    "런북에 무엇이 적혀 있든 에이전트 허용 목록에 있는 작업만 실행됩니다.",
  "Tasks run through the agent on the target node, never over SSH from the server.":
    "작업은 대상 노드의 에이전트를 통해 실행되며, 서버에서 SSH로 접속하지 않습니다.",
  "Service operations are limited to the agent's allowlist, and a restart needs approval.":
    "서비스 작업은 에이전트 허용 목록으로 제한되며, 재시작은 승인이 필요합니다.",
  "The reason is recorded in the audit trail; write what a reviewer would need to know.":
    "사유는 감사 기록에 남습니다. 검토자가 알아야 할 내용을 적으세요.",
  "A session opens only after another person approves it, and every keystroke and byte of output is recorded.":
    "세션은 다른 사람이 승인해야 열리며, 입력과 출력이 모두 기록됩니다.",
  "Recordings are masked for common secret patterns, capped, and expire on their own.":
    "녹화는 일반적인 비밀 패턴을 마스킹하고, 용량 제한과 자동 만료가 적용됩니다.",
  "The session runs as the agent's unprivileged account unless the host configures otherwise.":
    "호스트에서 따로 설정하지 않으면 세션은 에이전트의 비특권 계정으로 실행됩니다.",
  "An account signs in; what it may do comes from role bindings, not from the account itself.":
    "계정은 로그인 수단일 뿐이고, 권한은 계정이 아니라 역할 바인딩에서 옵니다.",
  "Assigning a role here creates the binding for you. Fine-grained access is managed under Role bindings.":
    "여기서 역할을 지정하면 바인딩이 함께 생성됩니다. 세부 권한은 역할 바인딩에서 관리합니다.",
  "Disabling blocks sign-in and ends existing sessions but keeps the account and its audit trail.":
    "비활성화하면 로그인이 막히고 기존 세션이 종료되지만, 계정과 감사 기록은 유지됩니다.",
  "A role is a list of resource and action pairs; * means every resource or every action.":
    "역할은 리소스와 동작의 쌍 목록입니다. *는 모든 리소스 또는 모든 동작을 뜻합니다.",
  "A role grants nothing on its own until a binding attaches it to a subject and a scope.":
    "역할만으로는 아무 권한도 없으며, 바인딩이 주체와 범위에 연결해야 효력이 생깁니다.",
  "System roles cannot be edited, so a working administrator role always remains.":
    "시스템 역할은 수정할 수 없어, 동작하는 관리자 역할이 항상 남습니다.",
  "A scope is the set of hierarchy paths a role binding applies to.":
    "범위는 역할 바인딩이 적용되는 계층 경로의 집합입니다.",
  "Paths match by prefix: production/dc-1 covers everything beneath it.":
    "경로는 접두사로 일치합니다. production/dc-1은 그 하위 전체를 포함합니다.",
  "A tag selector restricts the scope further to resources carrying every tag.":
    "태그 조건은 모든 태그를 가진 리소스로 범위를 더 좁힙니다.",
  "A binding is what actually grants access: it attaches a role to a subject within a scope.":
    "실제로 권한을 부여하는 것은 바인딩입니다. 범위 안에서 주체에 역할을 연결합니다.",
  "The subject is a local account or a team.": "주체는 로컬 계정 또는 팀입니다.",
  "An expiry makes the grant temporary; the binding stops applying once it passes.":
    "만료를 지정하면 한시적 권한이 되며, 지나면 바인딩이 적용되지 않습니다.",
  "A channel is where notifications go; the current type is a generic HTTP webhook.":
    "채널은 알림이 전송되는 곳이며, 현재 지원 형식은 일반 HTTP 웹훅입니다.",
  "Routes decide which alerts reach which channel; a channel referenced by a route cannot be deleted.":
    "어떤 알림이 어느 채널로 갈지는 경로가 정합니다. 경로가 참조하는 채널은 삭제할 수 없습니다.",
  "A route matches alerts by severity, event, scope, and tags, then sends them to its channels.":
    "경로는 심각도·이벤트·범위·태그로 알림을 매칭해 지정된 채널로 보냅니다.",
  "Evaluation stops at the first matching route unless it is set to continue.":
    "계속 진행으로 설정하지 않으면 처음 일치하는 경로에서 평가가 멈춥니다.",
  "An inhibition suppresses notification for target alerts while a matching source alert is active.":
    "원인 알림이 발생 중인 동안 대상 알림의 전송을 멈춥니다.",
  "The alert itself keeps firing; only its delivery is held back.":
    "알림 자체는 계속 발생하며, 전송만 보류됩니다.",
  "Equal labels decide what counts as related. With none, only alerts on the same resource are compared.":
    "동일 라벨이 연관 여부를 정합니다. 지정하지 않으면 같은 리소스의 알림만 비교합니다.",
  "Server URL": "서버 주소",
  "Install the binary": "바이너리 설치",
  "where the agent can replace it during a self-update":
    "자동 업데이트 시 에이전트가 교체할 수 있는 위치",
  Configure: "설정",
  "Install the unit and start it": "유닛 설치 후 시작",
  "environment=production, owner=platform": "environment=production, owner=platform",
  "ip=192.0.2.10, os=linux": "ip=192.0.2.10, os=linux",
  "leave blank to keep current": "비워 두면 현재 값 유지",
  "e.g. DC-1 Production": "예: DC-1 Production",
  "Filter nodes…": "노드 검색",
  "Filter sub-resources…": "세부 리소스 검색",
  "Create user": "사용자 생성",
  "Create team": "팀 생성",
  "Jane Smith": "홍길동",
  "at least 6 characters": "6자 이상",
  "Build the binary with": "다음으로 바이너리를 빌드하세요:",
  Logs: "로그",
  "Read a window of a node's logs on demand; nothing is shipped until you ask":
    "필요할 때 노드 로그의 특정 구간만 읽어옵니다. 요청 전에는 아무것도 전송되지 않습니다",
  "Journal read": "저널 조회",
  System: "시스템",
  Authentication: "인증",
  Secure: "보안",
  Kernel: "커널",
  "Read logs": "로그 읽기",
  "Last 30 minutes": "최근 30분",
  "Last 2 hours": "최근 2시간",
  "Last 24 hours": "최근 24시간",
  "Filter lines…": "줄 검색",
  LINES: "줄",
  ERRORS: "오류",
  WARNINGS: "경고",
  ACCESS: "접근",
  "Read from the node": "노드에서 읽음",
  "Failures and denials": "실패·거부",
  Warnings: "경고",
  "Sessions and sudo": "세션·sudo",
  "Waiting for the agent to answer…": "에이전트 응답 대기 중…",
  "Choose a node and a window, then read the logs": "노드와 구간을 고르고 로그를 읽으세요",
  "No agent-managed node to read from": "읽어올 에이전트 관리 노드가 없습니다",
  "The agent did not answer in time": "에이전트가 제한 시간 내에 응답하지 않았습니다",
  vCPU: "vCPU",
  "Disk I/O": "디스크 I/O",
  "Network I/O": "네트워크 I/O",
  Task: "작업",
  Hardware: "하드웨어",
  "No active alert on this resource": "이 리소스에 활성 알림이 없습니다",
  "No task or session recorded for this resource":
    "이 리소스에 기록된 작업이나 세션이 없습니다",
  "Saturated at 85%": "포화 기준 85%",
  "Receive and transmit": "수신 + 송신",
  "No active alert": "활성 알림 없음",
  "Last update": "최종 갱신",
  "Reboot logs": "재부팅 로그",
  "Kept across reboots": "재부팅 후에도 보존",
  "Lost at reboot": "재부팅 시 사라짐",
  "Approved by": "승인자",
  Requested: "요청 시각",
  Ended: "종료 시각",
  "Ran at": "실행 시각",
  Succeeded: "성공",
  Failed: "실패",
  "Awaiting approval": "승인 대기",
  Approved: "승인됨",
  Rejected: "거부됨",
  Closed: "종료",
  "Low risk": "낮음",
  "Medium risk": "보통",
  "High risk": "높음",
  "Deleted runbook": "삭제된 런북",
  "Filter by task, target, requester, or reason…":
    "작업·대상·요청자·사유 검색",
  "Filter executions…": "실행 기록 검색",
  "No task matches this filter": "조건에 맞는 작업이 없습니다",
  "No execution matches this filter": "조건에 맞는 실행 기록이 없습니다",
  "Infrastructure Map": "인프라 맵",
  "Whole-infrastructure view grouped by cluster, rack, or label — colored by load":
    "클러스터·랙·라벨로 묶어 부하에 따라 색으로 표시한 전체 인프라 화면",
  "Filter nodes and groups…": "노드·그룹 검색",
  "No node matches this filter": "조건에 맞는 노드가 없습니다",
  "Sub-resources": "세부 리소스",
  "No sub-resources": "세부 리소스 없음",
  Ungrouped: "그룹 없음",
  Idle: "유휴",
  Normal: "정상",
  Busy: "바쁨",
  Saturated: "포화",
  "By cluster": "클러스터별",
  "By rack": "랙별",
  "By label": "라벨별",
  "By zone": "존별",
  "View utilization": "이용률 보기",
  saturated: "포화",
  idle: "유휴",
  "Alert rules": "알림 규칙",
  "Notification routing": "알림 라우팅",
  Incidents: "장애",
  Infrastructure: "인프라",
  "All resources": "전체 리소스",
  "Physical hierarchy": "물리 계층",
  "Compute hierarchy": "컴퓨트 계층",
  "Service hierarchy": "서비스 계층",
  Groups: "그룹",
  "Node groups": "노드 그룹",
  "Dynamic groups": "동적 그룹",
  Tags: "태그",
  Inventory: "인벤토리",
  "Agent Fleet": "에이전트 플릿",
  Terminal: "터미널",
  Runbooks: "런북",
  Jobs: "작업",
  "Access Control": "접근 제어",
  Roles: "역할",
  Scopes: "범위",
  "Role bindings": "역할 바인딩",
  "Changes & Audit": "변경 & 감사",
  "Changes & audit": "변경 & 감사",

  // Status and severity words
  Critical: "심각",
  Emergency: "긴급",
  Notice: "공지",
  Debug: "디버그",
  Warning: "경고",
  Error: "오류",
  Info: "정보",
  Address: "주소",
  Healthy: "정상",
  Degraded: "저하",
  Offline: "오프라인",
  Online: "온라인",
  Unknown: "알 수 없음",
  Firing: "발생",
  Acknowledged: "확인됨",
  Silenced: "무음",
  Resolved: "해결됨",
  Gone: "사라짐",
  Active: "활성",
  Expired: "만료됨",
  Scheduled: "예정됨",
  healthy: "정상",
  warning: "경고",
  critical: "심각",
  unknown: "알 수 없음",
  connected: "연결됨",
  offline: "오프라인",
  static: "정적",
  dynamic: "동적",
  operator: "운영자",
  waiting: "대기 중",
  // Status values render lowercase in tables and pills; the capitalized keys
  // above only match prose, so each needs its own entry.
  resolved: "해결됨",
  firing: "발생",
  acknowledged: "확인됨",
  silenced: "무음",
  online: "온라인",
  active: "활성",
  expired: "만료됨",
  degraded: "저하",
  maintenance: "점검 중",
  // Log severities, as journald reports them.
  emerg: "긴급",
  alert: "위험",
  crit: "심각",
  err: "오류",
  notice: "알림",
  info: "정보",
  debug: "디버그",
  // Node group types.
  cluster: "클러스터",
  rack: "랙",
  service: "서비스",
  label: "레이블",
  // Agent capabilities, granted at install time. "actuator" is the host's
  // privileged helper: without it the agent can read a service's state and
  // change nothing, so it is named for what it lets the node do rather than
  // after the program.
  inventory: "인벤토리",
  metrics: "메트릭",
  terminal: "터미널",
  logs: "로그",
  services: "서비스 목록",
  protection: "보호 선언 수집",
  runbook: "절차 수행",
  runbook_safe: "절차 안전 수행",
  actuator: "호스트 조치 도우미",


  // Overview
  "Infrastructure overview": "인프라 개요",
  "Production · Live Server aggregation": "프로덕션 · 실시간 서버 집계",
  "NOC mode": "NOC 모드",
  Customize: "사용자 지정",
  "+ Create group": "+ 그룹 생성",
  "TOTAL RESOURCES": "전체 리소스",
  CRITICAL: "심각",
  WARNING: "경고",
  "AGENT COVERAGE": "에이전트 커버리지",
  "ACTIVE INCIDENTS": "활성 장애",
  "Aggregated resource health": "집계된 리소스 상태",
  "Online reporting agents": "온라인 보고 에이전트",
  "Open incident workflow": "진행 중인 장애 워크플로",
  "Group health": "그룹 상태",
  "Attention required": "주의 필요",
  "View all": "전체 보기",
  "Infrastructure heatmap": "인프라 히트맵",
  "Host utilization": "호스트 사용률",
  "Logged on the node": "노드에 기록됨",
  "Network throughput": "네트워크 처리량",
  "Last 1 hour": "최근 1시간",
  "Last 6 hours": "최근 6시간",
  "Last 7 days": "최근 7일",
  "Custom range": "직접 지정",
  "From": "시작",
  "To": "끝",
  "The log history cannot be read right now. Showing what this server has held in memory since it started.":
    "지금은 로그 이력을 읽을 수 없습니다. 이 서버가 시작된 뒤 메모리에 보관한 내용을 보여 줍니다.",
  "No active alerts": "활성 알림 없음",
  "Throughput (RX+TX)": "처리량 (수신+송신)",
  Throughput: "처리량",
  "Stale / idle": "오래됨 / 유휴",
  "Below 75%": "75% 미만",
  "75–90%": "75–90%",
  "90%+": "90% 이상",
  Stale: "오래됨",
  "No resources match the current fleet filters":
    "현재 플릿 필터와 일치하는 리소스가 없습니다",
  "Waiting for metric history": "메트릭 기록 대기 중",
  Health: "상태",
  "All groups": "전체 그룹",
  "All states": "전체 상태",
  "Anomalies first": "이상 항목 우선",

  // Metric tiles
  CPU: "CPU",
  Disk: "디스크",
  Network: "네트워크",
  "Live Agent data": "실시간 에이전트 데이터",
  "LIVE CPU": "실시간 CPU",
  "LIVE MEMORY": "실시간 메모리",
  "LIVE DISK": "실시간 디스크",
  "Current receive rate": "현재 수신 처리량",
  "Current transmit rate": "현재 송신 처리량",

  // Tables and common columns
  Resource: "리소스",
  resources: "리소스",
  Status: "상태",
  Group: "그룹",
  Workloads: "워크로드",
  Agent: "에이전트",
  "IP Address": "IP 주소",
  "IP address": "IP 주소",
  Updated: "업데이트됨",
  Action: "동작",
  Edit: "편집",
  Delete: "삭제",
  Remove: "제거",
  Save: "저장",
  Cancel: "취소",
  Confirm: "확인",
  Apply: "적용",
  Create: "생성",
  Type: "유형",
  Target: "대상",
  Source: "소스",
  Created: "생성됨",
  Name: "이름",
  Mode: "모드",
  Path: "경로",
  Members: "멤버",
  "Agent managed": "에이전트 관리됨",

  // Infrastructure explorer / detail
  "Infrastructure explorer": "인프라 탐색기",
  "Browse and manage every physical, virtual, and container resource":
    "모든 물리·가상·컨테이너 리소스를 탐색하고 관리합니다",
  Export: "내보내기",
  "+ Add resource": "+ 리소스 추가",
  "Bare metal": "베어메탈",
  Hypervisor: "하이퍼바이저",
  Node: "노드",
  VM: "VM",
  Container: "컨테이너",
  Process: "프로세스",
  "Critical only": "심각만",
  Hypervisors: "하이퍼바이저",
  VMs: "VM",
  Containers: "컨테이너",
  Processes: "프로세스",
  "Live server-side aggregation": "실시간 서버 집계",
  "Server unavailable": "서버 사용 불가",
  "All systems operational": "모든 시스템 정상",
  "Loading fleet status": "인프라 상태 불러오는 중",
  "Waiting for the first report from the server": "서버의 첫 보고를 기다리는 중",
  "No resources reporting": "보고 중인 리소스 없음",
  "Install an agent to see the fleet here": "에이전트를 설치하면 여기에 인프라가 표시됩니다",
  "Waiting for data": "데이터 대기 중",
  "Action required": "조치 필요",
  "Warnings to review": "검토할 경고",
  "Agents online": "온라인 에이전트",
  Previous: "이전",
  Next: "다음",
  List: "목록",
  Heatmap: "히트맵",
  "Open terminal": "터미널 열기",
  MEMORY: "메모리",
  DISK: "디스크",
  NETWORK: "네트워크",
  HEALTH: "상태",
  "Latest Agent sample": "최신 에이전트 샘플",
  "RX and TX rate": "수신 + 송신 처리량",
  "Alert-adjusted state": "알림 반영 상태",
  Attributes: "속성",
  "No attributes": "속성 없음",
  Relations: "관계",
  "No relations": "관계 없음",
  "Monitor, acknowledge, and resolve infrastructure anomalies":
    "인프라 이상을 모니터링, 확인, 해결합니다",
  "Silence rules": "무음 규칙",
  "+ New alert rule": "+ 새 알림 규칙",
  FIRING: "발생",
  ACKNOWLEDGED: "확인됨",
  RESOLVED: "해결됨",
  "Active conditions": "활성 조건",
  "Under investigation": "조사 중",
  "Immediate attention": "즉시 조치 필요",
  "Historical alerts": "과거 알림",
  "Metric rule condition": "메트릭 규칙 조건",
  WATCHES: "감시 대상",
  "A metric reading": "메트릭 값",
  "Service state": "서비스 상태",
  "VM stopped by its host": "호스트로 인한 VM 중지",
  "Fires when a VM crashes, or when libvirt reports it shut off or paused for a host reason: QEMU died, the guest failed to start, or its disk stopped answering (paused on an I/O error, as when NFS hangs). A VM its owner shut down, or an operator paused or destroyed, does not fire.":
    "VM이 크래시되거나, libvirt가 호스트 쪽 사유로 꺼짐·일시정지를 보고하면 발동합니다. QEMU 종료, 게스트 시작 실패, 디스크 응답 없음(NFS 장애처럼 I/O 오류로 일시정지) 등이 해당합니다. 소유자가 직접 끈 VM이나 운영자가 일시정지·강제 종료한 VM은 발동하지 않습니다.",
  "A VM rule watches libvirt guests for a stop the host caused, told apart by libvirt's reason: shut off after a crash or failed start, or paused on an I/O error. A guest shut down by its owner does not fire.":
    "VM 규칙은 호스트 때문에 멈춘 libvirt 게스트를 감시하며, libvirt가 알려 주는 사유로 구분합니다. 크래시나 시작 실패로 꺼진 경우, I/O 오류로 일시정지된 경우가 해당합니다. 소유자가 직접 종료한 게스트는 발동하지 않습니다.",
  "SERVICE UNITS": "서비스 유닛",
  "Fires when any of these systemd units is failed, stopped, restarting, or missing on a node. Each unit raises its own alert.":
    "노드에서 이 systemd 유닛 중 하나라도 실패·중지·재시작 중이거나 없으면 발동합니다. 유닛마다 알림이 따로 생깁니다.",
  "Add a target to see when this rule fires.": "감시 대상을 추가하면 이 규칙이 언제 발동하는지 표시됩니다.",
  "Process running": "프로세스 실행",
  "Port listening": "포트 수신 대기",
  "Mount present": "마운트 존재",
  PORTS: "포트",
  "MOUNT PATHS": "마운트 경로",
  "A process name, such as mysqld, or a command-line pattern between slashes, such as /java .*cloudstack/. Fires when no running process matches on a node. Each process raises its own alert.":
    "mysqld 같은 프로세스 이름, 또는 /java .*cloudstack/처럼 슬래시로 감싼 명령줄 패턴입니다. 노드에서 일치하는 실행 중 프로세스가 없으면 발동합니다. 프로세스마다 알림이 따로 생깁니다.",
  "A protocol and port, such as tcp/3306 or udp/53, or one address, such as tcp/10.0.0.5:443. Fires when nothing listens there on a node. A socket on 0.0.0.0 or :: counts for every address.":
    "tcp/3306, udp/53 같은 프로토콜과 포트, 또는 tcp/10.0.0.5:443처럼 주소 하나입니다. 노드에서 그곳을 수신 대기하는 소켓이 없으면 발동합니다. 0.0.0.0이나 ::에 바인딩된 소켓은 모든 주소로 칩니다.",
  "An absolute path, such as /var/lib/mysql. Fires when nothing is mounted there on a node.":
    "/var/lib/mysql 같은 절대 경로입니다. 노드에서 그 경로에 마운트된 것이 없으면 발동합니다.",
  Watched: "감시",
  "Watched targets": "감시 대상",
  Since: "감지 시각",
  Present: "있음",
  Absent: "없음",
  "Not in this kernel": "커널에 이 키가 없음",
  "Not reported by this agent": "이 에이전트가 보고하지 않음",
  "Agent update needed": "에이전트 업데이트 필요",
  "Waiting for the agent to apply its config": "에이전트가 수집 설정을 적용하기를 기다리는 중",
  "The agent refused its config": "에이전트가 수집 설정을 거부함",
  Unreadable: "읽을 수 없음",
  "No service, process, port, mount, or kernel parameter rule applies to this node":
    "이 노드에 적용되는 서비스·프로세스·포트·마운트·커널 파라미터 규칙이 없습니다",
  "Kernel parameter": "커널 파라미터",
  "KERNEL PARAMETERS": "커널 파라미터",
  "A key and the value it must hold, such as vm.swappiness=10 or net.ipv4.tcp_rmem=4096 131072 6291456. Fires when a node holds another value or lacks the key. Words are compared one by one and integers by value. Wildcards, kernel.random, keys naming a secret and keys ending in _key are refused.":
    "키와 기대값입니다. 예: vm.swappiness=10, net.ipv4.tcp_rmem=4096 131072 6291456. 노드의 값이 다르거나 키가 없으면 발동합니다. 값은 단어별로, 정수는 수치로 비교합니다. 와일드카드, kernel.random, secret이 들어간 키, _key로 끝나는 키는 받지 않습니다.",
  Matches: "일치",
  Mismatch: "불일치",
  Expected: "기대값",
  Actual: "현재값",
  Acknowledge: "확인",
  Resolve: "해결",
  "No server alerts": "서버 알림 없음",
  "DISK I/O": "디스크 I/O",
  Uptime: "가동 시간",
  Restarts: "재시작 횟수",
  Running: "실행 중",
  Restart: "재시작",
  production: "프로덕션",
  payment: "결제",
  "Last seen 8 seconds ago": "8초 전 마지막 확인",
  Maintenance: "유지보수",
  Summary: "요약",
  Metrics: "메트릭",
  Services: "서비스",

  // A node's services: what runs on it, which of them holds data worth
  // protecting, and what the operator answered about that.
  Kind: "종류",
  Stateful: "데이터 보유",
  "Stateful candidate": "데이터 보유 후보",
  "Candidate paths": "후보 경로",
  "Service discovery": "서비스 탐지",
  "Holds data": "데이터 보유",
  "No data path found": "데이터 경로 없음",
  "Verdict unknown": "판정 불가",
  "Unit properties unreadable": "유닛 속성을 읽을 수 없음",
  "Container mounts unreadable": "컨테이너 마운트를 읽을 수 없음",
  "Path list truncated": "경로 목록이 잘림",
  "No longer described": "더 이상 상세 정보가 보고되지 않음",
  "Unknown kind": "종류 알 수 없음",
  "The agent could not read this node's services": "에이전트가 이 노드의 서비스를 읽지 못했습니다",
  "This node's containers could not be read": "이 노드의 컨테이너를 읽지 못했습니다",
  "This report is out of date": "이 보고가 오래되었습니다",
  "This node runs no service": "이 노드에서 실행 중인 서비스가 없습니다",
  Missing: "사라짐",
  "Corrected by operator": "운영자 정정",
  "Confirmed by": "확인자",
  "Operator paths": "운영자 지정 경로",
  Configuration: "설정",
  "Only part of this node's services is shown": "이 노드의 서비스 일부만 표시됩니다",
  "Confirm or correct": "확인 또는 정정",
  "State directory": "상태 디렉터리",
  "Logs directory": "로그 디렉터리",
  "Working directory": "작업 디렉터리",
  "Writable path": "쓰기 가능 경로",
  "Bind mount": "바인드 마운트",
  Volume: "볼륨",
  "Database data directory": "데이터베이스 데이터 디렉터리",
  "Database data directory not found": "데이터베이스 데이터 디렉터리를 찾지 못했습니다",
  "Configuration directory": "설정 디렉터리",
  "Unit file": "유닛 파일",
  "Health check": "상태 점검",
  "No health check": "상태 점검 없음",
  "Listening port": "수신 포트",
  "Listening on port": "수신 중인 포트",
  "HTTP request": "HTTP 요청",
  "Unit active": "유닛 활성",
  DISCOVERED: "탐지 결과",
  "OPERATOR VERDICT": "운영자 판정",
  "DATA PATHS": "데이터 경로",
  "HEALTH CHECK": "상태 점검",
  "HEALTH CHECK PORT": "상태 점검 포트",
  "Keep the discovered verdict": "탐지 결과 유지",
  "Keeping the discovered verdict also clears a correction already recorded.":
    "탐지 결과를 유지하면 이미 기록된 정정도 함께 지워집니다.",
  "Comma-separated absolute paths, kept apart from the discovered ones. Leave empty to rely on what was discovered.":
    "쉼표로 구분한 절대 경로이며, 탐지된 경로와 별도로 보관됩니다. 비워 두면 탐지된 경로를 그대로 씁니다.",
  "Recorded for a later phase to run. Nothing probes it yet.":
    "이후 단계에서 실행하도록 기록만 해 둡니다. 아직 아무것도 점검하지 않습니다.",
  "Why this verdict": "이 판정의 사유",

  // Sites: where nodes are, and which site recovers for which.
  Sites: "사이트",
  Site: "사이트",
  "Group nodes by where they are, and say which site recovers for which":
    "노드를 위치별로 묶고, 어느 사이트가 어느 사이트를 복구할지 지정합니다",
  "+ Add site": "+ 사이트 추가",
  "Add site": "사이트 추가",
  "Create site": "사이트 생성",
  "Edit site": "사이트 편집",
  "Delete site": "사이트 삭제",
  "No sites": "사이트 없음",
  Primary: "주 사이트",
  Recovery: "복구 사이트",
  ROLE: "역할",
  NODES: "노드",
  "A node belongs to one site. Assigning one that another site holds is refused, and the refusal names that site.":
    "노드는 사이트 하나에만 속합니다. 다른 사이트가 가진 노드를 지정하면 거부되며, 거부 메시지에 그 사이트 이름이 들어갑니다.",
  "Nodes outside your scope": "권한 밖 노드",
  "Nodes outside your scope stay in this site when it is saved.":
    "권한 밖 노드는 저장해도 이 사이트에 그대로 남습니다.",
  "This removes the site. The nodes it held are not affected, and belong to no site until one is assigned.":
    "사이트를 삭제합니다. 속해 있던 노드는 그대로이며, 다시 지정하기 전까지 어느 사이트에도 속하지 않습니다.",

  // Protection groups: which services fail over together, how fast and how
  // completely they must come back, and what protects their data. The figures
  // are an operator's own answers, so the words around them say where each
  // came from and what it does not meet.
  "Protection groups": "보호 그룹",
  "Protection group": "보호 그룹",
  "Say which services fail over together, how fast they must come back, and what protects their data":
    "어떤 서비스가 함께 전환되는지, 얼마나 빨리 복구되어야 하는지, 그 데이터를 무엇이 지키는지 적어 둡니다",
  "+ Add protection group": "+ 보호 그룹 추가",
  "Add protection group": "보호 그룹 추가",
  "Create protection group": "보호 그룹 생성",
  "Edit protection group": "보호 그룹 편집",
  "Delete protection group": "보호 그룹 삭제",
  "No protection groups": "보호 그룹 없음",
  "This removes the protection group. The services it held are released and belong to no group until one is assigned.":
    "보호 그룹을 삭제합니다. 속해 있던 서비스는 보호 그룹에서 해제되며, 다시 지정하기 전까지 어느 그룹에도 속하지 않습니다.",
  "Standard and tier": "기준과 등급",
  "Recovery time": "복구 목표 시간",
  "Recovery point": "복구 목표 시점",
  "What it does not meet": "충족하지 못한 항목",
  "Not set": "정해지지 않음",
  "Not chosen yet": "아직 정하지 않음",
  "Nothing to answer for": "지적 사항 없음",
  "Services outside your scope": "권한 밖 서비스",
  "Protection sources outside your scope": "권한 밖 보호 수단",
  "This group follows a version of its standard this server no longer defines, so nothing is judged.":
    "이 그룹이 따르는 기준 버전을 이 서버가 더 이상 정의하지 않아, 아무것도 판정하지 않습니다.",
  "Does not meet a requirement": "의무 사항 미충족",
  "Differs from the chosen tier": "선택한 등급과 차이 있음",
  "No recovery time is set": "복구 목표 시간이 정해져 있지 않습니다",
  "No recovery point is set": "복구 목표 시점이 정해져 있지 않습니다",
  "The recovery time is longer than this standard allows":
    "복구 목표 시간이 이 기준이 허용하는 것보다 깁니다",
  "The recovery point is longer than this standard allows":
    "복구 목표 시점이 이 기준이 허용하는 것보다 깁니다",
  "No recovery site is chosen": "복구 사이트가 지정되어 있지 않습니다",
  "No tier of this standard is chosen": "이 기준의 등급이 지정되어 있지 않습니다",
  "The core business marking and the tier do not agree":
    "핵심업무 표시와 등급이 서로 맞지 않습니다",
  "This group does not meet something its standard asks for":
    "이 그룹이 기준이 요구하는 사항 중 하나를 충족하지 못했습니다",

  // The services nothing protects: the first thing a customer has to see.
  "Services holding data in no protection group": "어느 보호 그룹에도 없는, 데이터를 가진 서비스",
  "Every service that holds data is in a group": "데이터를 가진 서비스가 모두 그룹에 속해 있습니다",
  "Some nodes could not answer, so services they hold may be missing from this list.":
    "일부 노드가 응답하지 못해, 그 노드의 서비스가 이 목록에서 빠져 있을 수 있습니다.",
  "Nodes that could not answer": "응답하지 못한 노드",
  "More services hold data and are in no group than this table lists.":
    "데이터를 가지고 있으면서 어느 그룹에도 없는 서비스가 이 표에 나온 것보다 많습니다.",
  "This group follows an older version of this standard, and its figures are read against that version.":
    "이 그룹은 이 기준의 이전 버전을 따르며, 수치도 그 버전을 기준으로 판정합니다.",
  "Move this group to the newest version of this standard":
    "이 그룹을 이 기준의 최신 버전으로 옮기기",
  "What holds data": "데이터를 가진 부분",
  "Put in a group": "그룹에 넣기",
  Database: "데이터베이스",
  "No protection group exists yet. Create one and name this service in it.":
    "아직 보호 그룹이 없습니다. 먼저 그룹을 만들고 그 안에 이 서비스를 지정하세요.",
  "PROTECTION GROUP": "보호 그룹",
  "The service joins in the first start order. Edit the group to say when it starts.":
    "서비스는 시작 순서 1번으로 들어갑니다. 시작 순서는 그룹 편집에서 바꾸세요.",

  // The protection group form.
  "PRIMARY SITE": "주 사이트",
  "RECOVERY SITE": "복구 사이트",
  STANDARD: "기준",
  TIER: "등급",
  "RECOVERY TIME": "복구 목표 시간",
  "RECOVERY POINT": "복구 목표 시점",
  "CORE BUSINESS FUNCTION": "핵심업무",
  OWNER: "책임자",
  "WHO MAY DECLARE A DISASTER": "재해 선포 권한",
  SERVICES: "서비스",
  "PROTECTION SOURCES": "보호 수단",
  "SOURCE NAME": "보호 수단 이름",
  "COVERED PATHS": "보호 대상 경로",
  DATABASE: "데이터베이스",
  "RETENTION DAYS": "보관 일수",
  NODE: "노드",
  KIND: "종류",
  "+ Add protection source": "+ 보호 수단 추가",
  "This group carries a core business function": "이 그룹은 핵심업무를 담당합니다",
  "How long these services may be down before they are back, in minutes.":
    "이 서비스들이 복구될 때까지 중단되어 있어도 되는 시간입니다. 분 단위로 적으세요.",
  "How much recent data a recovery may lose, in minutes.":
    "복구할 때 잃어도 되는 최근 데이터의 양입니다. 분 단위로 적으세요.",
  "This standard names no number here, so this one is yours to choose.":
    "이 기준은 여기에 숫자를 정해 두지 않았으므로, 직접 정해야 합니다.",
  "No standard could be read, so saving this group will be refused.":
    "기준을 읽어 오지 못했습니다. 이 상태로 저장하면 거부됩니다.",
  "Choosing a tier fills in the figures that tier's standard gives.":
    "등급을 고르면 그 등급의 기준이 정한 수치가 채워집니다.",
  "Services outside your scope stay in this group when it is saved.":
    "권한 밖 서비스는 저장해도 이 그룹에 그대로 남습니다.",
  "Services with the same number start together, lowest first.":
    "같은 번호를 가진 서비스는 함께 시작하며, 번호가 작을수록 먼저 시작합니다.",
  "A service belongs to one protection group. Naming one that another group holds is refused, and the refusal names that group.":
    "서비스는 보호 그룹 하나에만 속합니다. 다른 그룹이 가진 서비스를 지정하면 거부되며, 거부 메시지에 그 그룹 이름이 들어갑니다.",
  "Comma-separated absolute paths, such as /var/lib/postgresql.":
    "쉼표로 구분한 절대 경로입니다. 예: /var/lib/postgresql",
  "Something that protects this group's data outside KloudView is recorded here too, so the cover is written down in full.":
    "KloudView 밖에서 이 그룹의 데이터를 지키는 수단도 여기에 적어 두어, 보호 범위를 빠짐없이 남깁니다.",
  "No service that holds data is free to join a group":
    "그룹에 넣을 수 있는, 데이터를 가진 서비스가 없습니다",
  // Prose the form shows as an example in an empty field.
  "The ledger and what it needs": "원장과 원장에 필요한 것들",
  "nightly, verified weekly": "매일 밤 수행, 주 1회 검증",
  "Filter by service or node…": "서비스나 노드로 검색…",
  "Start order": "시작 순서",
  "No tier": "등급 없음",
  // What protects a group's data. The tools are named as their makers name
  // them, and the words around a tool's name are translated. Two kinds name a
  // pair of tools, because one kind covers both forks: an operator picks the
  // row their own tool is in rather than learning which fork answers to the
  // other one's name.
  "PostgreSQL replication": "PostgreSQL 복제",
  "MySQL or MariaDB replication": "MySQL 또는 MariaDB 복제",
  "XtraBackup or mariabackup": "XtraBackup 또는 mariabackup",
  "Result file": "결과 파일",
  "Outside KloudView": "KloudView 밖의 수단",

  Events: "이벤트",
  "System information": "시스템 정보",
  Hostname: "호스트명",
  "Operating system": "운영 체제",
  "Agent version": "에이전트 버전",
  Serial: "시리얼",
  "Resource relations": "리소스 관계",
  "Physical parent": "물리 상위",

  // Hierarchy pages
  "Group path → Rack → Node": "그룹 경로 → 랙 → 노드",
  "Host → Hypervisor → Virtual machine → Runtime":
    "호스트 → 하이퍼바이저 → 가상 머신 → 런타임",
  "Service group → Container → Process": "서비스 그룹 → 컨테이너 → 프로세스",
  "+ Add group": "+ 그룹 추가",
  "+ Add relation": "+ 관계 추가",
  "Live hierarchy": "실시간 계층",
  "No matching hierarchy data": "일치하는 계층 데이터 없음",
  "Region → Datacenter → Room → Rack → Node":
    "리전 → 데이터센터 → 룸 → 랙 → 노드",
  "Cluster → Hypervisor → Virtual machine": "클러스터 → 하이퍼바이저 → 가상 머신",
  "Service → Component → Workload → Runtime":
    "서비스 → 컴포넌트 → 워크로드 → 런타임",
  "+ Add item": "+ 항목 추가",
  Hierarchy: "계층",
  "Expand all": "모두 펼치기",
  "Selected scope": "선택된 범위",
  Owner: "소유자",
  "Access scope": "접근 범위",
  "● Degraded": "● 저하",
  "View resources": "리소스 보기",

  // Groups / tags
  "Selector-managed membership based on resource tags":
    "리소스 태그 기반 셀렉터 관리 멤버십",
  "Manage physical and logical resource groups":
    "물리 및 논리 리소스 그룹을 관리합니다",
  "No groups configured": "구성된 그룹 없음",
  "Resource tags": "리소스 태그",
  "Tag index used by dynamic groups, alert selectors, and access scopes":
    "동적 그룹, 알림 셀렉터, 접근 범위에서 사용하는 태그 인덱스",
  "+ Add tagged resource": "+ 태그된 리소스 추가",
  Key: "키",
  Value: "값",
  Types: "유형",
  "No resource tags": "리소스 태그 없음",

  // Fleet / inventory
  "Agent fleet": "에이전트 플릿",
  "Registration, health, capabilities, and rollout management":
    "등록, 상태, 기능, 롤아웃 관리",
  "Sign in to the operations console": "운영 콘솔에 로그인",
  "Alerts are silenced": "알림이 무음 처리됨",
  inhibited: "억제됨",
  "An inhibition policy suppressed the notification for this alert. Nobody was paged.":
    "억제 정책에 따라 이 알림의 통지가 억제되었습니다. 아무에게도 전달되지 않았습니다.",
  "Sign in": "로그인",
  "Your session has ended. Sign in again.": "세션이 종료되었습니다. 다시 로그인하세요.",
  "Invalid username or password": "사용자 이름 또는 비밀번호가 올바르지 않습니다",
  USERNAME: "사용자 이름",
  PASSWORD: "비밀번호",
  "Install agent": "에이전트 설치",
  "Uninstall agent": "에이전트 제거",
  "Uninstall an agent": "에이전트 제거",
  "Remove record": "기록 삭제",
  "+ New batch…": "+ 일괄 작업…",
  "New batch operation": "일괄 작업 만들기",
  "Create batch": "일괄 작업 만들기",
  "Abort batch": "일괄 작업 중단",
  Abort: "중단",
  TARGETS: "대상",
  "ONLINE ONLY": "온라인만",
  "BATCH SIZE": "동시 실행 수",
  "STOP AFTER FAILURES": "허용 실패 수",
  "Skip agents that are offline now": "지금 오프라인인 에이전트 제외",
  "Hosts run in waves of the batch size. Once more hosts fail than the limit allows, the rest are canceled. Service restart needs one independent approval for the whole batch.":
    "호스트는 동시 실행 수만큼씩 나뉘어 실행됩니다. 실패한 호스트가 허용 수를 넘으면 나머지는 취소됩니다. 서비스 재시작은 일괄 작업 전체에 대해 독립된 승인 한 번이 필요합니다.",
  "Hosts that have not started are canceled. Hosts already running finish what they were given.":
    "시작하지 않은 호스트는 취소됩니다. 이미 실행 중인 호스트는 받은 작업을 끝냅니다.",
  "Failed host": "실패한 호스트",
  "Remove this agent's record": "이 에이전트의 기록 삭제",
  "ONE-LINE REMOVAL": "한 줄 제거",
  "Run this on the host you are removing. It stops and removes the service, its configuration, its identity and the account it runs as.":
    "제거할 호스트에서 실행하세요. 서비스와 설정, 신원 파일, 실행 계정까지 함께 제거합니다.",
  "Adding --dry-run prints what it would remove and changes nothing.":
    "--dry-run 을 붙이면 제거 대상만 출력하고 아무것도 바꾸지 않습니다.",
  "The console keeps that node and its history until its record is removed here as well, once the agent has gone offline.":
    "에이전트가 오프라인이 된 뒤 여기서 기록을 삭제하기 전까지, 콘솔은 해당 노드와 히스토리를 유지합니다.",
  "The agent record, its discovered resources, inventory, relations and metrics are removed from the console. This does not take the agent off its host.":
    "에이전트 기록과 발견된 리소스, 인벤토리, 관계, 메트릭이 콘솔에서 삭제됩니다. 호스트의 에이전트는 제거되지 않습니다.",
  "Virtual machines": "가상 머신",
  "Automatic updates": "자동 업데이트",
  "Discovers guests and reads their usage from the hypervisor. Needs the libvirt group.":
    "하이퍼바이저에서 게스트를 발견하고 사용량을 읽습니다. libvirt 그룹이 필요합니다.",
  "Lets the server replace the agent binary. Off unless chosen, and only over https. Without it, update the host by running the install command again.":
    "서버가 에이전트 바이너리를 교체할 수 있게 합니다. 선택해야 켜지며, https에서만 켤 수 있습니다. 끄면 설치 명령을 다시 실행해 호스트를 갱신합니다.",
  "Keeps the journal across reboots. A Storage= the host already sets is left alone.":
    "재부팅 후에도 저널을 보존합니다. 호스트에 이미 있는 Storage= 설정은 건드리지 않습니다.",
  "Upgrade agents": "에이전트 업그레이드",
  REGISTERED: "등록됨",
  ONLINE: "온라인",
  INVENTORY: "인벤토리",
  "LATEST VERSION": "최신 버전",
  "Connected to Server API": "서버 API에 연결됨",
  "Heartbeat within threshold": "임계값 내 하트비트",
  "Samples more than 5 minutes off the server's clock are refused or charted at the wrong time. Check time sync on this node.":
    "서버 시계와 5분 넘게 차이 나는 샘플은 거부되거나 잘못된 시각에 그려집니다. 이 노드의 시간 동기화를 확인하세요.",
  "Structured node reports": "구조화된 노드 보고서",
  "Initial development release": "초기 개발 릴리스",
  Version: "버전",
  Capabilities: "기능",
  "Last seen": "마지막 확인",
  "No agents registered": "등록된 에이전트 없음",
  "resource selected": "개 리소스 선택됨",
  "resources selected": "개 리소스 선택됨",
  "offline agents selected": "개 오프라인 에이전트 선택됨",
  "Set tag…": "태그 설정…",
  "Remove tag…": "태그 제거…",
  "Add to group…": "그룹에 추가…",
  "Delete…": "삭제…",
  "Set tag": "태그 설정",
  "Remove tag": "태그 제거",
  "Add to group": "그룹에 추가",
  "Delete resources": "리소스 삭제",
  "Remove agent records": "에이전트 기록 삭제",
  "Remove records": "기록 삭제",
  "Select this page": "이 페이지 선택",
  "Select every offline agent": "오프라인 에이전트 모두 선택",
  "Bulk change applied": "일괄 변경 완료",
  "Bulk change partly applied": "일괄 변경 일부 실패",
  "Resources deleted": "리소스 삭제됨",
  "Alerts deleted": "알림 삭제됨",
  "Agent records removed": "에이전트 기록 삭제됨",
  "The selected resources carry no tags": "선택한 리소스에 태그가 없습니다",
  "No static groups; dynamic groups follow their selector": "정적 그룹이 없습니다. 동적 그룹은 셀렉터를 따릅니다",
  "Maintenance…": "유지보수…",
  "End maintenance": "유지보수 종료",
  "Enter maintenance": "유지보수 시작",
  "Start maintenance": "유지보수 시작",
  "Silence…": "Silence…",
  "Silence alert": "알림 Silence",
  "8 hours": "8시간",
  "24 hours": "24시간",
  "Alerts on the covered resources are silenced and they show as in maintenance until the window ends.":
    "대상 리소스의 알림이 silence되고, 기간이 끝날 때까지 유지보수 중으로 표시됩니다.",
  "Server API is unavailable": "서버 API 사용 불가",
  "Host inventory": "호스트 인벤토리",
  "Latest hardware, operating system, runtime, VM, container, and process reports":
    "최신 하드웨어, 운영 체제, 런타임, VM, 컨테이너, 프로세스 보고서",
  Refresh: "새로고침",
  REPORTS: "보고서",
  AGENTS: "에이전트",
  CONTAINERS: "컨테이너",
  PROCESSES: "프로세스",
  "Latest report per Agent": "에이전트별 최신 보고서",
  "Registered fleet": "등록된 플릿",
  "Discovered guests": "발견된 게스트",
  "Discovered runtimes": "발견된 런타임",
  "Observed node processes": "관찰된 노드 프로세스",
  Host: "호스트",
  OS: "OS",
  Disks: "디스크",
  Interfaces: "인터페이스",
  Observed: "관찰됨",
  "View report": "보고서 보기",
  "Waiting for Agent inventory reports": "에이전트 인벤토리 보고서 대기 중",
  "Agent inventory": "에이전트 인벤토리",
  "Inventory report unavailable": "인벤토리 보고서 사용 불가",
  "Waiting for the first inventory report": "첫 인벤토리 보고서 대기 중",
  "Network interfaces": "네트워크 인터페이스",
  "unknown model": "알 수 없는 모델",
  "no address": "주소 없음",
  "Back to fleet": "플릿으로 돌아가기",
  "Refresh inventory": "인벤토리 새로고침",
  "CPU CORES": "CPU 코어",
  DISKS: "디스크",
  "Block devices": "블록 장치",
  "Not detected or unavailable": "감지되지 않았거나 사용 불가",

  // RBAC
  "Manage permissions by operational responsibility":
    "운영 책임별로 권한을 관리합니다",
  "Test access": "접근 테스트",
  "+ Create role": "+ 역할 생성",
  Permissions: "권한",
  Usage: "사용",
  Custom: "사용자 정의",
  View: "보기",
  "Access scopes": "접근 범위",
  "Manage hierarchical resource access boundaries":
    "계층적 리소스 접근 경계를 관리합니다",
  "+ Create scope": "+ 범위 생성",
  Scope: "범위",
  "Hierarchy paths": "계층 경로",
  "Tag selector": "태그 셀렉터",
  "Assign roles to users and teams within hierarchy scopes":
    "계층 범위 내에서 사용자와 팀에 역할을 할당합니다",
  "+ Create binding": "+ 바인딩 생성",
  Subject: "주체",
  Expires: "만료",
  Never: "없음",
  "No role bindings": "역할 바인딩 없음",

  // Jobs / operations
  "Track approved operations executed through managed agents":
    "관리 에이전트를 통해 실행된 승인 작업을 추적합니다",
  "+ Run diagnostic": "+ 진단 실행",
  TOTAL: "전체",
  RUNNING: "실행 중",
  APPROVAL: "승인",
  SUCCEEDED: "성공",
  "Server operations": "서버 작업",
  "Agent processing": "에이전트 처리 중",
  "Independent review": "독립 검토",
  "Completed operations": "완료된 작업",
  Operation: "작업",
  "Requested by": "요청자",
  Reason: "사유",
  Approve: "승인",
  "No operations requested": "요청된 작업 없음",

  // Incidents
  "Coordinate response and document infrastructure incidents":
    "인프라 장애 대응을 조율하고 문서화합니다",
  "+ Declare incident": "+ 장애 선언",
  ACTIVE: "활성",
  INVESTIGATING: "조사 중",
  MITIGATING: "완화 중",
  "Declared incidents": "선언된 장애",
  "Actions in progress": "진행 중인 조치",
  "Closed incidents": "종료된 장애",
  Severity: "심각도",
  Message: "메시지",
  "CPU of capacity": "CPU 가용량 대비",
  "Memory of capacity": "메모리 가용량 대비",
  Commander: "지휘자",
  Unassigned: "미할당",
  "No active incidents": "활성 장애 없음",
  "Infrastructure incident": "인프라 장애",
  "+ Note": "+ 노트",
  "Change status": "상태 변경",
  "Incident timeline": "장애 타임라인",
  "Loading timeline": "타임라인 로딩 중",
  "Incident details": "장애 세부 정보",

  // Alert rules / silences / routing
  "Manage metric thresholds, watched targets, duration, severity, and hierarchy scope":
    "메트릭 임계값, 감시 서비스, 지속 시간, 심각도, 계층 범위를 관리합니다",
  "+ Silence window": "+ 무음 창",
  "+ New rule": "+ 새 규칙",
  Rule: "규칙",
  Condition: "조건",
  Duration: "지속 시간",
  Enabled: "활성화",
  Disabled: "비활성화",
  "No alert rules configured": "구성된 알림 규칙 없음",
  "Silence windows": "무음 창",
  "Notice no.": "공지 번호",
  Deleted: "삭제됨",
  "Export rule changes": "규칙 변경 이력 내보내기",
  "REASON FOR CHANGE": "변경 사유",
  "Change ticket, or why the criteria change": "변경 티켓 번호 또는 기준을 바꾸는 이유",
  "Optional. Kept in the rule's change history.": "선택 사항입니다. 규칙의 변경 이력에 남습니다.",
  "No recorded changes": "기록된 변경이 없습니다",
  When: "일시",
  By: "변경자",
  Change: "변경",
  "Before → after": "변경 전 → 후",
  "Every change to this rule's criteria, newest first: who made it, the value before and after, and why. Changes are kept as long as the audit log keeps events.":
    "이 규칙의 기준이 바뀐 기록을 최근 순으로 보여 줍니다. 누가 바꿨는지, 바뀌기 전과 후의 값, 그리고 사유입니다. 기록은 감사 로그의 보존 기간 동안 남습니다.",
  "Every change to an alert rule during the period, one row per changed field: when, who, the value before and after, and the reason. Times are to the second in your time zone.":
    "기간 중 알림 규칙이 바뀐 기록입니다. 바뀐 항목마다 한 행에 일시, 변경자, 변경 전과 후의 값, 사유를 적습니다. 시간은 사용자 시간대 기준이며 초 단위까지 표시합니다.",
  "NOTICE NO.": "공지 번호",
  "BMC firmware update on rack 8": "8번 랙 BMC 펌웨어 업데이트",
  "The announcement of this work, if there is one.": "이 작업을 알린 공지가 있으면 그 번호입니다.",
  "Enter why alerts are being silenced": "알림을 무음 처리하는 사유를 입력하세요",
  "No alert was open during this window": "이 기간에 열려 있던 알림이 없습니다",
  "Started / resolved": "시작 / 해결",
  "Every alert on a covered resource that was open at some moment of the window. Silenced ones were held by it. A rule does not evaluate a silenced resource, so a condition that started and ended inside the window raised no alert.":
    "이 기간 중 한때라도 열려 있던, 적용 대상 리소스의 모든 알림입니다. silenced 상태인 알림은 이 무음 창이 보류한 것입니다. 무음 처리된 리소스는 규칙이 평가하지 않으므로, 기간 안에서 시작하고 끝난 상태는 알림으로 남지 않습니다.",
  "A reason is required, and the notice number ties the window to the announcement of the work. Alerts on a window lists every alert that was open during it.":
    "사유는 필수이며, 공지 번호로 이 무음 창과 작업 공지를 연결합니다. 무음 창의 알림 버튼은 기간 중 열려 있던 모든 알림을 보여 줍니다.",
  Selector: "셀렉터",
  Window: "기간",
  "No silence windows": "무음 창 없음",
  "Inhibition policies, webhook routes, and delivery status":
    "중복 알림 차단, 웹훅 라우트, 전달 상태",
  "+ Inhibition": "+ 차단 규칙",
  "+ Channel": "+ 채널",
  "+ Route": "+ 라우트",
  "Inhibition policies": "중복 알림 차단",
  "Equal labels": "동일 레이블",
  "same resource": "동일 리소스",
  "No inhibition policies": "차단 규칙 없음",
  "Webhook channels": "웹훅 채널",
  "No channels": "채널 없음",
  Routes: "라우트",
  "all severities": "모든 심각도",
  "No routes": "라우트 없음",
  "Recent deliveries": "최근 전달",
  Time: "시간",
  Alert: "알림",
  Event: "이벤트",
  Channel: "채널",
  Attempts: "시도 횟수",
  "No deliveries": "전달 없음",

  // Runbooks / executions
  "Predefined, reviewable infrastructure diagnosis and recovery":
    "사전 정의되고 검토 가능한 인프라 진단 및 복구",
  "+ Create runbook": "+ 런북 생성",
  Risk: "위험도",
  Steps: "단계",
  Description: "설명",
  Run: "실행",
  "No runbooks configured": "구성된 런북 없음",
  "Recent executions": "최근 실행",
  Execution: "실행",
  "No executions": "실행 없음",

  // Terminal
  "PTY stream": "PTY 스트림",
  Connected: "연결됨",
  Connecting: "연결 중",
  "Type a command and press Enter": "명령을 입력하고 Enter를 누르세요",
  "This identity has read-only terminal access.":
    "이 자격 증명은 읽기 전용 터미널 접근 권한이 있습니다.",
  "Close session": "세션 닫기",
  "No active terminal session. Create a request and obtain independent approval.":
    "활성 터미널 세션이 없습니다. 요청을 생성하고 독립 승인을 받으세요.",
  "Remote terminal": "원격 터미널",
  "Approval-controlled and audited sessions to managed nodes":
    "관리 노드에 대한 승인 제어 및 감사 세션",
  "+ Request session": "+ 세션 요청",
  "Session requests": "세션 요청",
  Recording: "녹화",
  "No sessions": "세션 없음",
  "alert selected": "건 알림 선택됨",
  "Tick the alerts an outage is showing through, then declare them as one incident.":
    "하나의 장애가 드러나고 있는 알림들을 체크한 뒤, 하나의 장애로 선언하세요.",
  "Nothing of this kind matches the current filters":
    "현재 필터에 맞는 항목이 이 종류에는 없습니다",
  "This page could not be drawn": "이 페이지를 그릴 수 없습니다",
  "The rest of the console still works — use the sidebar to move to another page. If this page keeps failing, reload with a fresh copy of the console (Ctrl+Shift+R).":
    "콘솔의 나머지는 정상입니다 — 사이드바로 다른 페이지로 이동하세요. 이 페이지가 계속 실패하면 콘솔을 새로 받아 다시 여세요(Ctrl+Shift+R).",
  "Click the screen to type, or enter a command here":
    "화면을 클릭해 입력하거나, 여기에 명령을 입력하세요",
  "is open in the terminal panel": "터미널 패널에서 열려 있습니다",
  "Show terminal": "터미널 보기",
  "Collapse terminal": "터미널 접기",
  "Expand panel": "패널 넓히기",
  "Restore panel": "패널 되돌리기",
  "● Active · Connected": "● 활성 · 연결됨",
  "● Active · Connecting": "● 활성 · 연결 중",
  "● Active · Reconnecting": "● 활성 · 다시 연결 중",

  // Audit
  "Immutable activity trail for API, Agent, approval, and terminal changes":
    "API, 에이전트, 승인, 터미널 변경에 대한 불변 활동 기록",
  "Export page": "페이지 내보내기",
  Actor: "행위자",
  People: "사람",
  Unauthenticated: "인증 없음",
  Everyone: "전체",
  "Any action": "모든 작업",
  "No events match this filter": "필터에 맞는 이벤트가 없습니다",
  Result: "결과",

  // Generic / placeholder pages
  "Automate repeatable infrastructure diagnosis and recovery":
    "반복 가능한 인프라 진단 및 복구를 자동화합니다",
  "Asset inventory": "자산 인벤토리",
  "Search hardware, software, ownership, and lifecycle data":
    "하드웨어, 소프트웨어, 소유권, 수명 주기 데이터를 검색합니다",
  "Review infrastructure changes and operator activity":
    "인프라 변경 및 운영자 활동을 검토합니다",
  "Schedule and manage maintenance windows": "유지보수 창을 예약하고 관리합니다",
  "Track bulk, scheduled, and remote operations":
    "대량, 예약, 원격 작업을 추적합니다",
  "Manage rule-based resource membership": "규칙 기반 리소스 멤버십을 관리합니다",
  "Manage resource classification keys and values":
    "리소스 분류 키와 값을 관리합니다",
  "Manage users and access status": "사용자와 접근 상태를 관리합니다",
  "Manage ownership and team membership": "소유권과 팀 멤버십을 관리합니다",
  "Access requests": "접근 요청",
  "Review temporary and elevated access requests":
    "임시 및 상승된 접근 요청을 검토합니다",
  Management: "관리",
  "Manage KloudView resources": "KloudView 리소스를 관리합니다",
  "+ Create": "+ 생성",
  HEALTHY: "정상",
  ATTENTION: "주의",
  UPDATED: "업데이트됨",
  "All managed resources": "전체 관리 리소스",
  "Requires review": "검토 필요",
  "Live data": "실시간 데이터",
  "Recent activity": "최근 활동",

  // Modals — form labels
  NAME: "이름",
  KEY: "키",
  VALUE: "값",
  GROUP: "그룹",
  TYPE: "유형",
  TAGS: "태그",
  ATTRIBUTES: "속성",
  "e.g. legacy-node-01": "예: legacy-node-01",
  ALIAS: "별칭",
  "e.g. Billing DB": "예: Billing DB",
  "Shown in place of the name across the console. Agents never change it; leave empty to show the name.":
    "콘솔 전체에서 이름 대신 표시됩니다. 에이전트가 바꾸지 않으며, 비워 두면 이름이 표시됩니다.",
  "This resource is described by its agent. Only the alias and tags can be changed here.":
    "에이전트가 관리하는 리소스입니다. 여기서는 별칭과 태그만 바꿀 수 있습니다.",
  "SUBJECT ID": "주체 ID",
  ROLE: "역할",
  SCOPE: "범위",
  "EXPIRES AT": "만료 시각",
  "user or team ID": "사용자 또는 팀 ID",
  METRIC: "메트릭",
  CONDITION: "조건",
  DURATION: "지속 시간",
  SEVERITY: "심각도",
  ENABLED: "활성화",
  "TAG SELECTOR": "태그 선택자",
  START: "시작",
  END: "종료",
  "Planned rack maintenance": "예정된 랙 유지보수",
  "Matching active alerts become silenced. New matching alerts are suppressed during this window.":
    "일치하는 활성 알림은 무음 처리됩니다. 이 기간 동안 새로 일치하는 알림도 전송되지 않습니다.",
  "SOURCE SEVERITY": "소스 심각도",
  "TARGET SEVERITY": "대상 심각도",
  "EQUAL LABELS": "동일 레이블",
  "Critical suppresses warning": "심각 발생 시 경고 차단",
  "cluster, service · empty means same resource":
    "cluster, service · 비어 있으면 동일 리소스",
  "WEBHOOK URL": "웹훅 URL",
  "Platform webhook": "플랫폼 웹훅",
  CHANNELS: "채널",
  SEVERITIES: "심각도",
  EVENTS: "이벤트",
  "Critical production": "프로덕션 심각",
  CONTINUE: "계속",
  "Stop after route": "경로 후 중지",
  "Continue matching": "계속 매칭",
  OPERATION: "작업",
  SERVICE: "서비스",
  // The step editor: what each action does, and the inputs it takes. A step
  // carries the name of an entry in the host's own declaration, never an
  // address, an interface or a connection string, so the notes say where the
  // value is looked up.
  "Reads this node's inventory again. It changes nothing.":
    "이 노드의 인벤토리를 다시 읽습니다. 바뀌는 것은 없습니다.",
  "Reads what systemd says about one unit. It changes nothing.":
    "systemd가 유닛 하나에 대해 보고하는 내용을 읽습니다. 바뀌는 것은 없습니다.",
  "Restarts the unit on the host.": "호스트에서 해당 유닛을 재시작합니다.",
  "Starts the unit on the host.": "호스트에서 해당 유닛을 시작합니다.",
  "Stops the unit and holds it down, so nothing on the host brings it back.":
    "해당 유닛을 중지하고 내려간 상태로 붙잡아 두어, 호스트의 어떤 것도 다시 올리지 못하게 합니다.",
  "Releases the hold. It does not start the unit.":
    "붙잡아 둔 상태를 해제합니다. 유닛을 시작하지는 않습니다.",
  "Promotes the standby this entry names. A cluster that has accepted writes cannot be put back, so this has no undo.":
    "이 항목이 가리키는 스탠바이를 승격합니다. 쓰기를 받아들인 클러스터는 되돌릴 수 없으므로, 이 작업에는 되돌리기가 없습니다.",
  "Brings up the address this entry names, on the interface the host's own file gives it.":
    "이 항목이 가리키는 주소를, 호스트 파일에 적힌 인터페이스에 올립니다.",
  "Takes down the address this entry names.": "이 항목이 가리키는 주소를 내립니다.",
  "This console does not write this action. The step is kept exactly as it was stored.":
    "이 콘솔은 이 작업을 작성하지 않습니다. 이 단계는 저장된 그대로 유지됩니다.",
  "Restores the backup this entry names into its own directory on the host, starts the database from it, checks the data came back, measures how long it took and removes it. It writes a copy of real customer data onto the host, so a person has to approve it first. It is not a recovery switchover drill.":
    "이 항목이 가리키는 백업본을 호스트의 전용 디렉터리로 되살리고, 그것으로 데이터베이스를 띄워 데이터가 돌아왔는지 확인하고, 걸린 시간을 재고, 다시 지웁니다. 실제 고객 데이터의 사본을 호스트에 쓰므로 사람의 승인이 먼저 있어야 합니다. 재해복구전환훈련이 아닙니다.",
  "Reads what the drill came to, from the host's own record. It changes nothing.":
    "복구 시험이 어떻게 끝났는지 호스트 자신의 기록에서 읽습니다. 아무것도 바꾸지 않습니다.",
  "Ends the drill and removes what it restored, whatever state it is in. This is what undoes starting one.":
    "상태와 상관없이 복구 시험을 끝내고 되살린 것을 지웁니다. 시험 시작을 되돌리는 동작입니다.",
  CLUSTER: "클러스터",
  "SYSTEM IDENTIFIER": "시스템 식별자",
  "RESTORE DRILL":
    "복구 시험",
  "PROTECTION GROUP":
    "보호 그룹",
  "Names an entry in the host's /etc/kloudview/actions.json. Which backup is read, where it is restored to, under which account and within which limits all live there, and nothing a procedure carries can change them.":
    "호스트의 /etc/kloudview/actions.json 안의 항목 이름입니다. 어느 백업을 읽을지, 어디에 되살릴지, 어떤 계정으로, 어떤 한도 안에서 할지는 모두 거기에 있고, 절차가 담고 오는 값으로는 바꿀 수 없습니다.",
  "Which group this drill is evidence about. It never reaches the host. A host may only file a drill against a group it is part of.":
    "이 시험이 어느 그룹에 대한 증거인지입니다. 호스트에는 전달되지 않습니다. 호스트는 자신이 속한 그룹에 대해서만 시험 결과를 올릴 수 있습니다.",
  "LEAST WAL RECEIVED": "최소 수신 WAL 위치",
  "ADDRESS ENTRY": "주소 항목",
  "Names an entry in the host's /etc/kloudview/actions.json, not a connection string.":
    "호스트의 /etc/kloudview/actions.json에 선언된 항목 이름이며, 접속 문자열이 아닙니다.",
  "The cluster's own identifier, as SELECT system_identifier FROM pg_control_system() reports it. The host reads its own and refuses a promote on any other cluster.":
    "SELECT system_identifier FROM pg_control_system()이 보고하는 클러스터 자신의 식별자입니다. 호스트는 자기 값을 읽어, 다른 클러스터에 대한 승격은 거부합니다.",
  "Optional. The host refuses the promote unless the standby has received at least this much. Leave it empty to promote whatever it has.":
    "선택 입력입니다. 스탠바이가 최소한 이만큼 수신하지 않았다면 호스트가 승격을 거부합니다. 비워 두면 수신한 만큼으로 승격합니다.",
  "Names an entry in the host's /etc/kloudview/actions.json. The address and the interface live there.":
    "호스트의 /etc/kloudview/actions.json에 선언된 항목 이름입니다. 주소와 인터페이스는 그 파일에 들어 있습니다.",
  "This procedure changes the host, so it is high risk and needs an approval. The server refuses it at any lower risk.":
    "이 절차는 호스트를 변경하므로 위험도는 높음이며 승인이 필요합니다. 서버는 더 낮은 위험도로는 이 절차를 거부합니다.",
  RISK: "위험도",
  DESCRIPTION: "설명",
  "Node inventory refresh": "노드 인벤토리 새로고침",
  "+ Add step": "+ 단계 추가",
  "ROLE NAME": "역할 이름",
  PERMISSIONS: "권한",
  "System roles are immutable.": "시스템 역할은 변경할 수 없습니다.",
  "+ Add permission": "+ 권한 추가",
  "GROUP NAME": "그룹 이름",
  "e.g. Rack-08": "예: Rack-08",
  "GROUP TYPE": "그룹 유형",
  "Physical rack": "물리 랙",
  Cluster: "클러스터",
  Environment: "환경",
  PARENT: "상위",
  "No parent": "상위 없음",
  PATH: "경로",
  "MEMBERSHIP MODE": "멤버십 모드",
  Static: "정적",
  Dynamic: "동적",
  "SCOPE NAME": "범위 이름",
  "HIERARCHY PATH": "계층 경로",
  "System scopes are immutable.": "시스템 범위는 변경할 수 없습니다.",
  SUBJECT: "주체",
  "RESOURCE / ACTION": "리소스 / 동작",
  "● Allowed": "● 허용됨",
  TARGET: "대상",
  REASON: "사유",
  "Incident, ticket, or operational reason": "장애, 티켓 또는 운영 사유",
  "ACCESS REASON": "접근 사유",
  "TARGET NODE": "대상 노드",
  "No connected agents": "연결된 에이전트 없음",
  "OPERATION NOTE": "작업 메모",
  "Reason for this action": "이 작업의 사유",
  NOTE: "메모",
  "Optional note": "선택 메모",
  TITLE: "제목",
  RESOURCE: "리소스",
  "RELATED ALERT": "관련 알림",
  "No related alert": "관련 알림 없음",
  COMMANDER: "지휘자",
  "Customer-facing impact": "고객 대상 영향",
  ASSIGNEE: "담당자",
  SUMMARY: "요약",
  STATUS: "상태",
  "ASSIGN TO": "할당 대상",
  "Me (Boan Kim)": "나 (Boan Kim)",
  "Platform Operations": "플랫폼 운영팀",
  "Network Team": "네트워크 팀",
  "Add investigation notes…": "조사 메모 추가…",
  "Investigation finding or mitigation update": "조사 결과 또는 완화 업데이트",
  "Operational reason and related incident": "운영 사유 및 관련 장애",
  RESULT: "결과",
  "REQUESTED BY": "요청자",
  "DEFAULT GROUPING": "기본 그룹화",
  "HEATMAP METRIC": "히트맵 메트릭",
  "RESOURCE PATH": "리소스 경로",
  SOURCE: "소스",
  RELATION: "관계",
  hosts: "호스팅",
  runs: "실행",
  contains: "포함",
  "depends on": "종속",
  "role=database": "role=database",

  // Modals — titles and messages
  "Create runbook": "런북 생성",
  "Edit runbook": "런북 편집",
  "Delete runbook": "런북 삭제",
  "The runbook definition will be removed. Execution history remains.":
    "런북 정의가 제거됩니다. 실행 이력은 유지됩니다.",
  "Execute runbook": "런북 실행",
  "Steps execute sequentially. High-risk runbooks require independent approval.":
    "단계는 순차적으로 실행됩니다. 고위험 런북은 독립적인 승인이 필요합니다.",
  "Start execution": "실행 시작",
  "Approve runbook execution": "런북 실행 승인",
  "The execution plan and targets were reviewed. Approval will release the first blocked step.":
    "실행 계획과 대상이 검토되었습니다. 승인하면 처음 차단된 단계가 해제됩니다.",
  "Request terminal session": "터미널 세션 요청",
  "Independent approval required. Session input and output will be audited.":
    "독립적인 승인이 필요합니다. 세션 입력과 출력이 감사됩니다.",
  "Request session": "세션 요청",
  "Approve terminal session": "터미널 세션 승인",
  "Approval will activate this audited terminal session. The requester and approver are recorded separately.":
    "승인하면 감사 대상 터미널 세션이 활성화됩니다. 요청자와 승인자는 별도로 기록됩니다.",
  "Close terminal session": "터미널 세션 닫기",
  "The active session will be closed and retained in the audit trail.":
    "활성 세션이 닫히고 감사 추적에 보관됩니다.",
  "Masked terminal recording": "마스킹된 터미널 녹화",
  truncated: "잘림",
  "Download JSON": "JSON 다운로드",
  Close: "닫기",
  "Delete terminal recording": "터미널 녹화 삭제",
  "This permanently deletes the masked input and output recording.":
    "마스킹된 입력 및 출력 녹화가 영구적으로 삭제됩니다.",
  "Delete recording": "녹화 삭제",
  "Create node group": "노드 그룹 생성",
  "Edit node group": "노드 그룹 편집",
  "Manage members": "멤버 관리",
  "Dynamic membership:": "동적 멤버십:",
  "CURRENT MEMBERS": "현재 멤버",
  "No members": "멤버 없음",
  "ADD RESOURCES": "리소스 추가",
  "All resources assigned": "모든 리소스가 할당됨",
  "Selected": "선택됨",
  "Nothing to choose from": "선택할 항목 없음",
  "Delete node group": "노드 그룹 삭제",
  "The group will be removed. Member resources remain available.":
    "그룹이 제거됩니다. 멤버 리소스는 계속 사용할 수 있습니다.",
  "Request secure terminal session": "보안 터미널 세션 요청",
  "Independent approval is required before commands can run.":
    "명령을 실행하기 전에 독립적인 승인이 필요합니다.",
  Request: "요청",
  "This will restart the selected service on node-042.":
    "node-042에서 선택한 서비스를 재시작합니다.",
  "A brief service interruption may occur.": "짧은 서비스 중단이 발생할 수 있습니다.",
  "Restart service": "서비스 재시작",
  "Enter maintenance mode": "유지보수 모드 시작",
  "1 hour": "1시간",
  "4 hours": "4시간",
  "Until manually disabled": "수동으로 비활성화할 때까지",
  "Enable maintenance": "유지보수 활성화",
  "Disconnect terminal?": "터미널 연결을 끊으시겠습니까?",
  "The active terminal session will be closed and saved to the audit log.":
    "활성 터미널 세션이 닫히고 감사 로그에 저장됩니다.",
  Disconnect: "연결 끊기",
  "Export complete": "내보내기 완료",
  "Approve high-risk operation": "고위험 작업 승인",
  "The requester cannot approve their own operation.":
    "요청자는 자신의 작업을 승인할 수 없습니다.",
  "the requester cannot approve their own operation; this needs a second identity, or a role holding operations:approve-self":
    "요청자는 자신의 작업을 승인할 수 없습니다. 다른 신원이 필요하거나, operations:approve-self 권한을 가진 역할이 필요합니다",
  "the requester cannot approve their own execution; this needs a second identity, or a role holding runbooks:approve-self":
    "요청자는 자신의 실행을 승인할 수 없습니다. 다른 신원이 필요하거나, runbooks:approve-self 권한을 가진 역할이 필요합니다",
  "the requester cannot approve their own session; this needs a second identity, or a role holding terminal:approve-self":
    "요청자는 자신의 세션을 승인할 수 없습니다. 다른 신원이 필요하거나, terminal:approve-self 권한을 가진 역할이 필요합니다",
  "Approve operation": "작업 승인",
  Notifications: "알림",
  "This workflow is connected to the interactive prototype.":
    "이 워크플로우는 대화형 프로토타입에 연결되어 있습니다.",
  "Permission denied": "권한 거부",
  "Resource lookup failed": "리소스 조회 실패",
  "Resource not found": "리소스를 찾을 수 없음",
  "Incident not found": "인시던트를 찾을 수 없음",
  "Incident lookup failed": "인시던트 조회 실패",
  "The link points at a record that no longer exists.":
    "이 링크가 가리키는 기록이 더 이상 존재하지 않습니다.",
  "The record could not be loaded.": "기록을 불러올 수 없습니다.",
  "Critical infrastructure condition is currently firing.":
    "심각한 인프라 상태가 현재 발생 중입니다.",
  "Metric refresh failed": "지표 새로고침 실패",
  "Terminal unavailable": "터미널 사용 불가",
  "The PTY stream is not connected.": "PTY 스트림이 연결되어 있지 않습니다.",
  "Terminal connection failed": "터미널 연결 실패",
  "Terminal refresh failed": "터미널 새로고침 실패",
  "Resource search failed": "리소스 검색 실패",
  "Overview refresh failed": "개요 새로고침 실패",
  "Audit refresh failed": "감사 새로고침 실패",
  "Membership removed": "멤버십 제거됨",
  "Resource removed from static group.": "정적 그룹에서 리소스가 제거되었습니다.",
  "Request failed": "요청 실패",
  "Request completed successfully.": "요청이 성공적으로 완료되었습니다.",
  "Customize overview": "개요 사용자 지정",
  "Environment scope": "환경 범위",
  "The selected path is validated against the current identity before data is loaded.":
    "선택한 경로는 데이터를 로드하기 전에 현재 자격 증명에 대해 검증됩니다.",
  "KloudView help": "KloudView 도움말",
  "Fleet health, utilization, and anomaly triage":
    "플릿 상태, 사용률 및 이상 징후 분류",
  "Resource hierarchy and CRUD": "리소스 계층 및 CRUD",
  "Enrollment and inventory state": "등록 및 인벤토리 상태",
  "Approval-controlled terminal and runbooks": "승인 제어 터미널 및 런북",
  "Project documentation: README.md and docs/":
    "프로젝트 문서: README.md 및 docs/",
  "API endpoint": "API 엔드포인트",
  Identity: "아이덴티티",
  "API state": "API 상태",
  "Install Agent": "에이전트 설치",
  "Build the single binary and install the supplied systemd unit.":
    "단일 바이너리를 빌드하고 제공된 systemd 유닛을 설치하세요.",
  "Set the Server URL and enrollment token in /etc/kloudview/agent.env before starting the service.":
    "서비스를 시작하기 전에 /etc/kloudview/agent.env에 서버 URL과 등록 토큰을 설정하세요.",
  "Agent upgrade": "에이전트 업그레이드",
  "Remote upgrade remains locked until a signed release source is configured. This prevents an unsigned binary rollout from the management plane.":
    "서명된 릴리스 소스가 구성될 때까지 원격 업그레이드는 잠긴 상태로 유지됩니다. 이는 관리 플레인에서 서명되지 않은 바이너리 배포를 방지합니다.",
  "Use the packaged systemd deployment workflow for the current development build.":
    "현재 개발 빌드에는 패키지된 systemd 배포 워크플로를 사용하세요.",
  "Hierarchy selected": "계층 선택됨",
  "Use View resources to inspect this scope.":
    "이 범위를 검사하려면 리소스 보기를 사용하세요.",
  "Unavailable route": "사용할 수 없는 경로",
  "This page is not part of the active navigation.":
    "이 페이지는 활성 내비게이션에 포함되어 있지 않습니다.",
  "Add unmanaged resource": "비관리 리소스 추가",
  "Create resource": "리소스 생성",
  "Add resource relation": "리소스 관계 추가",
  "Create relation": "관계 생성",
  "Delete resource relation": "리소스 관계 삭제",
  "The resources remain available. Only this topology edge is removed.":
    "리소스는 계속 사용할 수 있습니다. 이 토폴로지 엣지만 제거됩니다.",
  "Delete unmanaged resource": "비관리 리소스 삭제",
  "Relations, group memberships, and stored metrics for this resource will also be removed.":
    "이 리소스의 관계, 그룹 멤버십 및 저장된 메트릭도 함께 제거됩니다.",
  "Create role": "역할 생성",
  "System role": "시스템 역할",
  "Edit role": "역할 편집",
  "Delete custom role": "사용자 정의 역할 삭제",
  "This role will be removed after active bindings are reviewed.":
    "이 역할은 활성 바인딩을 검토한 후 제거됩니다.",
  "Create access scope": "접근 범위 생성",
  "Create scope": "범위 생성",
  "System scope": "시스템 범위",
  "Edit access scope": "접근 범위 편집",
  "Delete access scope": "접근 범위 삭제",
  "Scopes referenced by role bindings cannot be deleted.":
    "역할 바인딩에서 참조하는 범위는 삭제할 수 없습니다.",
  "Create role binding": "역할 바인딩 생성",
  "Create binding": "바인딩 생성",
  "Edit role binding": "역할 바인딩 편집",
  "Delete role binding": "역할 바인딩 삭제",
  "Assigned access will be revoked immediately.":
    "할당된 접근 권한이 즉시 취소됩니다.",
  "Access simulator": "접근 시뮬레이터",
  "Remove offline agent": "오프라인 에이전트 제거",
  "The Agent record, discovered resources, inventory, relations, and metrics will be removed.":
    "에이전트 레코드, 검색된 리소스, 인벤토리, 관계 및 메트릭이 제거됩니다.",
  "Update alert": "알림 업데이트",
  "Delete alert": "알림 삭제",
  "Delete selected": "선택 삭제",
  "Delete selected alerts": "선택한 알림 삭제",
  "The selected alert records will be removed.": "선택한 알림 레코드가 제거됩니다.",
  "Select every alert in this filter": "이 필터의 모든 알림 선택",
  "The alert record will be removed.": "알림 레코드가 제거됩니다.",
  "Add incident note": "장애 노트 추가",
  "Add note": "노트 추가",
  "Change incident status": "장애 상태 변경",
  "Update status": "상태 업데이트",
  "Delete incident": "장애 삭제",
  "The incident and its timeline will be removed.":
    "장애와 해당 타임라인이 제거됩니다.",
  "Run agent diagnostic": "에이전트 진단 실행",
  "Check service status": "서비스 상태 확인",
  "Service restart requires independent approval. Agent allowlist enforcement remains authoritative.":
    "서비스 재시작에는 독립적인 승인이 필요합니다. 에이전트 허용 목록 적용이 최종 권한을 갖습니다.",
  "Run diagnostic": "진단 실행",
  "Declare incident": "장애 선언",
  "Create silence window": "무음 창 생성",
  "Create silence": "무음 생성",
  "Edit silence window": "무음 창 편집",
  "Delete silence window": "무음 창 삭제",
  "Matching alert rules will resume evaluation immediately.":
    "일치하는 알림 규칙이 즉시 평가를 재개합니다.",
  "Create alert rule": "알림 규칙 생성",
  "Create rule": "규칙 생성",
  "Edit alert rule": "알림 규칙 편집",
  "Delete alert rule": "알림 규칙 삭제",
  "The selected rule will stop evaluating new metric samples.":
    "선택한 규칙은 새 메트릭 샘플 평가를 중지합니다.",
  "Edit inhibition": "차단 규칙 편집",
  "Create inhibition": "차단 규칙 생성",
  "Delete inhibition": "차단 규칙 삭제",
  "Suppressed alerts may become eligible for notification immediately.":
    "차단되던 알림이 즉시 전송 대상이 됩니다.",
  "Edit webhook channel": "웹훅 채널 편집",
  "Create webhook channel": "웹훅 채널 생성",
  "Delete channel": "채널 삭제",
  "Channels referenced by a route cannot be deleted.":
    "경로에서 참조하는 채널은 삭제할 수 없습니다.",
  "Edit notification route": "알림 경로 편집",
  "Create notification route": "알림 경로 생성",
  "Delete route": "경로 삭제",
  "New alerts will no longer be sent through this route.":
    "새 알림은 더 이상 이 경로를 통해 전송되지 않습니다.",

  // Judgement sheets (정기 판정표): the day list, one day's sheet, and the
  // dialogs that generate and confirm a day.
  "Judgement sheets": "판정표",
  "Judgement sheet": "판정표",
  "The daily inspection record: every resource against every check item that applies to it":
    "일일 점검 기록입니다. 모든 리소스를 해당되는 모든 점검 항목에 대해 판정합니다.",
  "+ Generate sheet": "+ 판정표 생성",
  "Inspection days": "점검일 목록",
  "Inspection day": "점검일",
  "Click a day to read its sheet": "날짜를 누르면 그날의 판정표를 봅니다",
  "No day has been judged yet": "아직 판정된 날짜가 없습니다",
  "Judged rows": "판정 항목 수",
  Generation: "생성",
  Confirmation: "확인 여부",
  Generated: "생성됨",
  "Generation failed": "생성 실패",
  Confirmed: "확인됨",
  "Awaiting confirmation": "확인 대기",
  "Reading this day's sheet": "이 날짜의 판정표를 읽는 중입니다",
  "Reading this day's sheet…": "이 날짜의 판정표를 읽는 중…",
  "This day could not be judged, so it carries no rows. Generate it again once the reason below is dealt with.":
    "이 날짜는 판정할 수 없어 항목이 없습니다. 아래 사유를 해결한 뒤 다시 생성하세요.",
  "Download CSV": "CSV 내려받기",
  "Confirm sheet": "판정표 확인",
  "Confirmed by": "확인자",
  "Confirmed at": "확인 시각",
  "This day has not been confirmed yet": "이 날짜는 아직 확인되지 않았습니다",
  "This day judges resources outside your scope, so it cannot be signed off here":
    "이 날짜에는 권한 범위 밖의 리소스가 포함되어 있어 여기서 확인할 수 없습니다",
  "This day could not be judged, so there is nothing to sign off":
    "이 날짜는 판정하지 못해 확인할 내용이 없습니다",
  // Why a day could not be judged: one fixed line per class of failure, as the
  // server records it. The error behind it stays in the server's log.
  "the metric history could not be read": "메트릭 이력을 읽지 못했습니다",
  "the day took too long to read": "점검 기간을 읽는 데 시간이 너무 오래 걸렸습니다",
  "the day could not be judged": "이 날짜를 판정하지 못했습니다",
  "No row holds this verdict": "이 판정에 해당하는 항목이 없습니다",
  "This day was judged with no rows": "이 날짜는 판정 항목 없이 생성되었습니다",
  // The four verdicts and the check item every node carries beside its rules.
  Abnormal: "이상",
  "Pending judgement": "판정 대기",
  "No status": "상태 없음",
  Collection: "수집",
  "Check item": "점검 항목",
  Verdict: "판정",
  Peak: "최고값",
  Collected: "수집률",
  Uncollected: "미수집 시간",
  Evidence: "근거",
  // Why a row was judged the way it was.
  "Over the threshold for its duration": "지속 시간 동안 임계값 초과",
  "Breach was inside a silence window": "임계값 초과가 무음 기간 안에 있었음",
  "Collection failed on this day and the one before": "이 날짜와 전날 모두 수집 실패",
  "Collection failed on this day": "이 날짜에 수집 실패",
  "The reading never arrived": "측정값이 수집되지 않음",
  "Within the threshold all period": "점검 기간 내내 임계값 이내",
  "Of those, inside a silence window": "그중 무음 기간에 포함된 구간",
  "Whether the period was collected at all": "점검 기간이 수집되었는지 여부",
  "Failed on this day and the one before": "이 날짜와 전날 모두 실패",
  "Failed on this day": "이 날짜에 실패",
  None: "없음",
  Show: "보기",
  Hide: "접기",
  "Generate judgement sheet": "판정표 생성",
  "INSPECTION DAY": "점검일",
  "The period runs from 09:00 the day before to 09:00 on the day chosen. A day whose period has not ended yet is refused, and a day already confirmed is never rewritten.":
    "점검 기간은 전날 09:00부터 선택한 날 09:00까지입니다. 기간이 끝나지 않은 날짜는 거부되며, 이미 확인된 날짜는 다시 쓰이지 않습니다.",
  Generate: "생성",
  "Confirm judgement sheet": "판정표 확인",
  "What was checked, and what was done about it": "무엇을 점검했고 어떤 조치를 했는지",
  "A confirmed day is the signed record of that day: it cannot be confirmed or generated again.":
    "확인된 날짜는 그날의 서명된 기록이므로 다시 확인하거나 생성할 수 없습니다.",
  // A confirmation signs the version of the day that was read, so a day judged
  // again while it was open is refused and read again.
  "The sheet changed": "판정표가 변경되었습니다",
  "This day was judged again while it was open. The sheet has been read again; read it and confirm.":
    "이 날짜는 열려 있는 동안 다시 판정되었습니다. 판정표를 다시 불러왔으니 내용을 읽고 다시 확인하세요.",
  "Judgement sheets refresh failed": "판정표 목록 갱신 실패",
  "Judgement sheet not found": "판정표를 찾을 수 없음",
  "Judgement sheet lookup failed": "판정표 조회 실패",
  "Download failed": "다운로드 실패",

  // DR readiness (재해복구 준비 상태): for each protection group, whether it could
  // be recovered if it failed now, and within the target it signed up to. Every
  // sentence the page can print is one of a fixed set, so every one of them is
  // here: a reason read in English on a Korean console is a reason nobody
  // reads. The verdicts, the events and the items come first.
  "DR readiness": "재해복구 준비 상태",
  "Daily DR sheets": "일일 재해복구 점검표",
  "DR sheet": "재해복구 점검표",
  "For each protection group: if it fails now, can we recover it, and within the target":
    "보호 그룹마다 지금 장애가 나면 복구할 수 있는지, 목표 시간 안에 복구되는지 답합니다",
  "Protection groups, worst first": "보호 그룹, 심각한 순서",
  "Click a group to read what its verdict was based on": "그룹을 누르면 그 판정의 근거를 봅니다",
  "No protection group has been judged yet": "아직 판정된 보호 그룹이 없습니다",
  "Nothing has been judged for this group yet": "이 그룹은 아직 판정된 내용이 없습니다",
  Readiness: "복구 준비 상태",
  Overall: "종합",
  "Since when": "이 상태가 된 시각",
  "Not judged yet": "아직 판정하지 않음",
  "Not checked yet": "아직 확인하지 않는 항목",
  "What it is about": "대상",
  "Next step": "다음 조치",
  "This product's own rule": "KloudView 자체 기준",
  "Part of the reason for this verdict is outside your scope":
    "이 판정 근거의 일부가 권한 범위 밖에 있습니다",
  "Findings outside your scope": "권한 밖 지적 사항",
  "A restore drill reads one backup back on a host and measures it":
    "복구 시험은 호스트에서 백업본 하나를 실제로 되살려 보고 시간을 재는 것입니다",
  "It is not a recovery switchover drill: it does not fail anything over, move an address or rehearse anybody, so it does not satisfy 전자금융감독규정 제23조제10항, 제24조제1항 or 행정안전부고시 제20조.":
    "재해복구전환훈련이 아닙니다. 전환도, 주소 이동도, 인력 훈련도 하지 않으므로 전자금융감독규정 제23조제10항·제24조제1항이나 행정안전부고시 제20조를 충족하지 않습니다.",
  "These five readiness labels and their order are KloudView's own, not an official standard.":
    "이 다섯 가지 복구 판정 이름과 그 순서는 KloudView가 정한 것이며 공식 표준이 아닙니다.",
  // The five verdicts, worst first.
  "Not recoverable": "복구 불가",
  "Cannot tell": "확인 불가",
  "Misses the target": "목표 미달",
  "Needs work": "보완 필요",
  Ready: "준비됨",
  // The three events a group is judged against, and the items of each.
  "Server failure": "서버 고장",
  "Data damage or deletion": "데이터 손상·삭제",
  "Site disaster": "사이트 재해",
  "What is covered": "보호 범위",
  "How recent": "최신성",
  "Whether the copy is sound": "사본 무결성",
  "Where the copy is": "사본 위치",
  "Restore test": "복구 시험",
  "What you are approving": "당신이 승인하는 내용",
  "Next real switchover drill due": "다음 실제 전환훈련 기한",
  "A real switchover drill is due now": "실제 전환훈련 기한이 지났습니다",
  "Last one that stood as a proof": "증명으로 선 마지막 훈련",
  "No switchover drill has ever been recorded, so there is no date to count a year from":
    "전환훈련 기록이 하나도 없어, 1년을 셀 기준 날짜가 없습니다",
  "days left": "일 남음",
  "days overdue": "일 지남",
  "Whether a switchover could run": "전환이 실행될 수 있는지",
  "Whether it has been switched over": "실제로 전환해 본 적이 있는지",
  Switchover: "재해복구전환",
  "This server has not yet worked out whether a switchover of this group could run":
    "이 서버가 이 그룹의 전환이 실행될 수 있는지를 아직 확인하지 않았습니다",
  "Wait for the next round. This server reads every group's switchover plan on its own slower one; to see it now, open this group's failover plan.":
    "다음 회차를 기다리세요. 이 서버는 각 그룹의 전환 계획을 더 느린 자체 주기로 읽습니다. 지금 보려면 이 그룹의 페일오버 계획을 여세요.",
  "This group's switchover plan could not be built, so what stands in the way of one is not known":
    "이 그룹의 전환 계획을 만들 수 없어, 전환을 가로막는 것이 무엇인지 알 수 없습니다",
  "Open this group's failover plan and read what it says. A plan that cannot be built is a group this product cannot answer for.":
    "이 그룹의 페일오버 계획을 열어 내용을 읽으세요. 계획을 만들 수 없는 그룹은 이 제품이 답할 수 없는 그룹입니다.",
  "This group's own switchover plan has something blocking in it, so a switchover of it would refuse to start":
    "이 그룹 자신의 전환 계획에 차단 사유가 있어, 전환을 시작하려 해도 거부됩니다",
  "Open this group's failover plan and close what it lists as blocking. Until then the recovery time this group promised rests on a switchover that would refuse to start.":
    "이 그룹의 페일오버 계획을 열어 차단 사유로 적힌 것을 해소하세요. 그때까지 이 그룹이 약속한 복구시간은 시작조차 거부되는 전환 위에 놓여 있습니다.",
  "A switchover of this group could run, with things its own plan says are still open":
    "이 그룹의 전환은 실행될 수 있지만, 계획 자신이 아직 열려 있다고 적은 것들이 있습니다",
  "Open this group's failover plan and close what it lists. Each one is a step somebody would be doing by hand in the middle of a recovery.":
    "이 그룹의 페일오버 계획을 열어 적힌 것들을 해소하세요. 하나하나가 복구 도중에 누군가 손으로 해야 할 일입니다.",
  "This group's switchover records did not read back, so what the last switch came to is not known here":
    "이 그룹의 전환 기록을 되읽지 못해, 마지막 전환이 어떻게 끝났는지 여기서는 알 수 없습니다",
  "Check the server's own logs for what failed to read. A record that cannot be read is neither a switch that worked nor one that did not.":
    "무엇을 읽지 못했는지 서버 자신의 로그에서 확인하세요. 읽히지 않는 기록은 성공한 전환도 실패한 전환도 아닙니다.",
  "Nothing records this group ever having been switched over to its recovery side":
    "이 그룹을 복구 쪽으로 전환해 본 기록이 하나도 없습니다",
  "Declare a drill of this group, have a second person approve it, switch it over for real and bring it back. A recovery site nobody has ever served from is a recovery site nobody knows about.":
    "이 그룹의 훈련을 선언하고, 다른 한 사람이 승인하게 하고, 실제로 전환했다가 되돌리세요. 한 번도 서비스를 내보낸 적 없는 재해복구센터는 아무도 알지 못하는 재해복구센터입니다.",
  "This group's last switch was carried out with a server never stopped from writing, so whether two servers wrote to one set of data is not known":
    "이 그룹의 마지막 전환은 쓰기를 멈추지 않은 서버를 남겨 둔 채 진행되었습니다. 두 서버가 같은 데이터에 동시에 썼는지 알 수 없습니다",
  "Open that switch's own record and find out what that server was doing. Until somebody says, two servers writing to one set of data cannot be ruled out, and nothing read afterwards would tell it apart from a clean switch.":
    "그 전환 자신의 기록을 열어 그 서버가 무엇을 하고 있었는지 확인하세요. 누군가 확인해 주기 전까지 두 서버가 같은 데이터에 썼을 가능성을 배제할 수 없고, 나중에 읽는 어떤 것으로도 깨끗한 전환과 구별되지 않습니다.",
  "This group's last switch did not get to the end": "이 그룹의 마지막 전환은 끝까지 가지 못했습니다",
  "Open the switch's own record, step by step, and fix what stopped it. This is the only check on this page where somebody actually tried to recover this group.":
    "그 전환 자신의 기록을 단계별로 열어, 무엇이 멈추게 했는지 고치세요. 이 페이지에서 누군가 실제로 이 그룹을 복구해 본 유일한 항목입니다.",
  "This group's last switch finished without anything confirming the service answered afterwards, so it measured no recovery time":
    "이 그룹의 마지막 전환은 끝난 뒤 서비스가 응답하는지 아무것도 확인하지 않고 종료되어, 복구시간을 재지 못했습니다",
  "Record a service check for this group's members, reachable from outside every host, and switch over again. The recovery time is measured to the moment the service is confirmed normal, and without that moment there is no figure.":
    "이 그룹 구성원에 대해 모든 호스트 바깥에서 닿는 서비스 점검을 등록하고 다시 전환하세요. 복구시간은 서비스가 정상임을 확인한 시점까지로 재며, 그 시점이 없으면 숫자도 없습니다.",
  "This group's last switch that stood as a proof is more than a year old":
    "증명으로 설 수 있는 이 그룹의 마지막 전환이 1년을 넘었습니다",
  "Declare another drill of this group and switch it over. Both documents that ask for a real switch ask for one every year.":
    "이 그룹의 훈련을 다시 선언하고 전환하세요. 실제 전환을 요구하는 두 문서 모두 연 1회 이상을 요구합니다.",
  "Every server in this group's last switch was settled on two people's word and none had its power reported off by its controller, so cutting the power has not been rehearsed":
    "이 그룹의 마지막 전환에서는 쓸 수 있었던 서버가 모두 두 사람의 확인으로만 정리되었고 제어기가 전원이 꺼졌다고 보고한 서버는 없어, 전원 차단은 훈련되지 않았습니다",
  "Record a power controller for the hosts that would be stopped, and use it in the next drill. Two people's word is the settlement left when a controller is dead, and a drill that only ever used it has rehearsed the paperwork and not the fence.":
    "멈추게 될 호스트의 전원 컨트롤러를 등록하고 다음 훈련에서 사용하세요. 두 사람의 확인은 컨트롤러가 죽었을 때 남는 수단이고, 그것만 써 본 훈련은 서류만 연습하고 차단은 연습하지 않은 것입니다.",
  "This group was switched over and nothing records it coming back, so the way home is unproven and what was written on the recovery side is still only there":
    "이 그룹은 전환되었고 되돌아온 기록이 없습니다. 돌아오는 길은 입증되지 않았고, 복구 쪽에서 쓴 데이터는 아직 그쪽에만 있습니다",
  "Rebuild the old side as a standby from the side that took over, then run this group's failback and let it finish. Until it does, what was written at the recovery site is only there.":
    "넘겨받은 쪽을 기준으로 옛 쪽을 대기 서버로 다시 만든 다음, 이 그룹의 페일백을 실행해 끝까지 보내세요. 그전까지 재해복구센터에서 쓴 데이터는 그쪽에만 있습니다.",
  "This group's last switch read no position off the standby before promoting it, so it says nothing about how much data a real switch would lose":
    "이 그룹의 마지막 전환은 승격 전에 대기 서버의 위치를 읽지 않아, 실제 전환에서 얼마나 잃을지에 대해 아무것도 말해 주지 않습니다",
  "Nothing is wrong on the hosts. Read this beside the freshness check: a switch that did not read the standby's position says nothing about what a real one would lose.":
    "호스트에는 문제가 없습니다. 최신성 항목과 함께 읽으세요. 대기 서버의 위치를 읽지 않은 전환은 실제 전환의 손실에 대해 말해 주지 않습니다.",
  "Switching this group over took longer than the recovery time it set, measured from the declaration to the service being confirmed normal":
    "선언 시점부터 서비스가 정상임을 확인한 시점까지로 재었을 때, 이 그룹의 전환은 스스로 정한 복구시간을 넘겼습니다",
  "Open the switch's own record for where the time went -- the minutes spent waiting for a person are usually most of it -- or raise the target to one this group can meet.":
    "시간이 어디로 갔는지 그 전환 자신의 기록에서 확인하거나 — 사람을 기다린 시간이 대개 대부분입니다 — 이 그룹이 지킬 수 있는 목표로 올리세요.",
  // The numbers a reason is about.
  "Age of the newest recovery point": "가장 최근 복구 시점의 경과 시간",
  "Recovery point objective": "복구 목표 시점",
  "Size of the newest copy": "최신 사본 크기",
  "Usual size of the earlier copies": "이전 사본들의 통상 크기",
  "Deliberate delay of this replica": "이 복제본에 설정된 의도적 지연",
  // The two units a replica's distance is measured in, never converted into
  // one another: PostgreSQL reports bytes behind its primary, MySQL and
  // MariaDB transactions behind their source.
  "Distance behind its primary": "주 서버보다 뒤처진 양",
  "Distance behind its source": "소스 서버보다 뒤처진 양",
  // What one piece of evidence was read from.
  "Protection report": "보호 보고",
  "Backup copy": "백업 사본",
  Replica: "복제본",
  Archive: "WAL 보관",
  Declaration: "보호 선언 파일",
  "Restore drill": "복구 시험",
  "Ready means every check this product makes passes. It does not mean this group will recover: these are not checked at all and are never counted as passing.":
    "‘준비됨’은 이 제품이 하는 모든 점검을 통과했다는 뜻입니다. 이 그룹이 실제로 복구된다는 뜻은 아닙니다. 아래 항목들은 아예 점검하지 않으며, 통과로 세지 않습니다.",
  // A group's restore drills: the stages one measured, what it checked and
  // what it left behind.
  "Restore drills":
    "복구 시험 기록",
  "Reading this group's restore drills":
    "이 그룹의 복구 시험 기록을 읽는 중입니다",
  "This group's restore drills could not be read":
    "이 그룹의 복구 시험 기록을 읽지 못했습니다",
  "No restore drill has been recorded for this group":
    "이 그룹에 기록된 복구 시험이 없습니다",
  "Preparing the directory":
    "디렉터리 준비",
  "Restoring":
    "되살리기",
  "Finishing recovery":
    "복구 마무리",
  "Starting":
    "기동",
  "Checking":
    "점검",
  "Removing it again":
    "다시 지우기",
  "In all":
    "합계",
  "Removed": "지워짐",
  "Still on the host":
    "호스트에 그대로 남음",
  "Restored up to":
    "되살아난 시점",
  "The restored database put no time against the point it reached":
    "되살아난 데이터베이스가 도달 지점에 대한 시각을 내놓지 못했습니다",
  "At the recovery site":
    "재해복구 사이트에서",
  "Not at the recovery site":
    "재해복구 사이트가 아님",
  "What it left behind":
    "남긴 것",
  "Measured":
    "측정값",
  "Drill":
    "시험",
  "Checks":
    "점검 항목",
  "Nothing was read": "읽은 것 없음",
  "Read from": "읽은 위치",
  Received: "수신 시각",
  // Why each rule fired. The figures travel beside the sentence rather than in
  // it: a sentence with a number in it cannot be translated as a whole.
  "This node's agent does not read what protects it, so nothing about it could be read":
    "이 노드의 에이전트는 보호 수단을 읽지 않으므로, 이 노드에 대해 읽은 것이 없습니다",
  "This node's agent reads what protects it but has sent nothing yet":
    "이 노드의 에이전트는 보호 수단을 읽지만 아직 아무것도 보내지 않았습니다",
  "The last reading from this node is too old to judge from":
    "이 노드에서 마지막으로 받은 측정값이 너무 오래되어 판정 근거로 쓸 수 없습니다",
  "This node's agent is offline, so nothing current was read from it":
    "이 노드의 에이전트가 오프라인이어서 현재 상태를 읽지 못했습니다",
  "This node's clock is ahead of the server's, so no time it reports is trusted":
    "이 노드의 시계가 서버보다 앞서 있어, 이 노드가 보고하는 시각을 믿을 수 없습니다",
  "The file that declares what protects this node is not there":
    "이 노드의 보호 수단을 적어 두는 선언 파일이 없습니다",
  "The file that declares what protects this node can be written by anyone, so it was not read":
    "이 노드의 보호 선언 파일을 누구나 쓸 수 있어 읽지 않았습니다",
  "The file that declares what protects this node could not be read":
    "이 노드의 보호 선언 파일을 읽지 못했습니다",
  "This group names something that protects it, and the node reported nothing about it":
    "이 그룹이 적어 둔 보호 수단에 대해 노드가 아무것도 보고하지 않았습니다",
  "The node could not read what this protection source did":
    "이 보호 수단이 무엇을 했는지 노드가 읽지 못했습니다",
  "What this node runs could not be read, so what is covered is unknown":
    "이 노드가 무엇을 실행하는지 읽지 못해, 보호 범위를 알 수 없습니다",
  "This group names nothing that protects its data":
    "이 그룹에는 데이터를 지키는 수단이 하나도 적혀 있지 않습니다",
  "Nothing usable protects a place this service keeps its data":
    "이 서비스가 데이터를 두는 곳을 지키는, 쓸 수 있는 수단이 없습니다",
  "Nothing protects a place this service keeps its configuration":
    "이 서비스가 설정을 두는 곳을 지키는 수단이 없습니다",
  "Nothing found where this service keeps its data, so whether it is covered is unknown":
    "이 서비스가 데이터를 어디에 두는지 찾지 못해, 보호 여부를 알 수 없습니다",
  "This group names a service the node does not report":
    "이 그룹이 적어 둔 서비스를 노드가 보고하지 않습니다",
  "Only a replica covers this service, and a replica copies a deletion as fast as it copies anything else":
    "이 서비스를 덮는 것이 복제본뿐입니다. 복제본은 삭제도 다른 변경과 똑같이 그대로 따라 지웁니다",
  "Only a deliberately delayed replica covers this service, which holds a deletion off for the length of its delay and is not a point anybody can restore to":
    "이 서비스를 덮는 것이 의도적으로 지연시킨 복제본뿐입니다. 이 복제본은 지연 시간만큼 삭제를 늦출 뿐, 누군가 되돌아갈 수 있는 시점은 아닙니다",
  "Add a backup of this service. The delay buys time to notice a deletion and stop the replica before it applies one; it does not let anyone pick a moment to go back to, and once the delay has run out the deletion is applied like anything else.":
    "이 서비스의 백업을 추가하십시오. 지연은 삭제를 알아차리고 복제본이 적용하기 전에 멈출 시간을 벌어 줄 뿐, 되돌아갈 시점을 고르게 해 주지는 않습니다. 지연 시간이 지나면 삭제도 다른 변경과 똑같이 적용됩니다.",
  "The only thing covering this service is outside KloudView, so nothing here can read whether it worked":
    "이 서비스를 덮는 것이 KloudView 밖의 수단뿐이어서, 제대로 동작했는지 여기서 읽을 수 없습니다",
  "This group has not said how much recent data a recovery may lose, so there is nothing to judge the newest copy against":
    "이 그룹은 복구할 때 잃어도 되는 최근 데이터의 양을 정해 두지 않아, 최신 사본을 견줄 기준이 없습니다",
  "There is no copy and no caught-up replica this service could be recovered from":
    "이 서비스를 복구할 수 있는 사본도, 따라잡은 복제본도 없습니다",
  "The newest thing this service could be recovered from is older than this group allows":
    "이 서비스를 복구할 수 있는 가장 최근 시점이, 이 그룹이 허용하는 것보다 오래되었습니다",
  "This database is not keeping its write-ahead log, so between copies there is no moment to go back to":
    "이 데이터베이스가 WAL을 보관하지 않아, 사본과 사본 사이로 되돌릴 시점이 없습니다",
  "This database's write-ahead log is failing to archive, so the moments between copies are being lost":
    "이 데이터베이스의 WAL 보관이 실패하고 있어, 사본 사이의 시점들이 사라지고 있습니다",
  "Nothing proves this database's write-ahead log is being kept, so the newest copy is the only moment to go back to":
    "이 데이터베이스의 WAL이 보관되고 있다는 근거가 없어, 되돌릴 수 있는 시점은 최신 사본뿐입니다",
  // MySQL and MariaDB: the binary log is this engine's own point-in-time
  // record, so it is named as the engine names it rather than as WAL.
  "This database's binary log is off, so between copies there is no moment to go back to":
    "이 데이터베이스의 바이너리 로그가 꺼져 있어, 사본과 사본 사이로 되돌릴 시점이 없습니다",
  "Turn log_bin on for this database, and keep a copy of the log where the backups are kept. Without it a deletion costs everything written since the last copy, and no replica can be built from this server either.":
    "이 데이터베이스에서 log_bin 을 켜고, 그 로그의 사본을 백업과 같은 곳에 보관하십시오. 이것이 없으면 삭제 한 번에 마지막 사본 이후 기록된 모든 것을 잃으며, 이 서버로부터 복제본을 구성할 수도 없습니다.",
  "This database acknowledges commits it has not yet written to disk, so losing the host loses transactions the application was told had succeeded":
    "이 데이터베이스가 아직 디스크에 기록하지 않은 커밋을 성공으로 응답하고 있어, 호스트를 잃으면 애플리케이션이 성공했다고 전달받은 트랜잭션까지 함께 잃습니다",
  "Set sync_binlog=1 and innodb_flush_log_at_trx_commit=1 on this database. MariaDB ships sync_binlog=0, so this is the default rather than a choice somebody made, and it means an acknowledged commit can go with the machine.":
    "이 데이터베이스에 sync_binlog=1 과 innodb_flush_log_at_trx_commit=1 을 설정하십시오. MariaDB 는 sync_binlog=0 으로 배포되므로 이것은 누군가 선택한 값이 아니라 기본값이며, 성공으로 응답한 커밋이 장비와 함께 사라질 수 있다는 뜻입니다.",
  "No copy of this source has been checked against what it holds":
    "이 보호 수단의 사본 가운데 내용이 검증된 것이 없습니다",
  "The newest copy of this source that was read back was read back longer ago than a copy should go unverified":
    "이 보호 수단에서 가장 최근에 검증된 사본의 검증 시점이, 사본을 검증하지 않고 두어도 되는 기간보다 오래되었습니다",
  "A backup wrote its last result longer ago than the window the operator themselves declared for it, which is evidence it stopped running":
    "백업이 마지막 결과를 기록한 시점이 운영자가 직접 선언한 주기보다 오래되었으며, 이는 백업이 중단되었다는 증거입니다",
  "A newer copy exists and nothing records where it is kept, so whether this event leaves it behind is not known: the recovery point shown is the older one that certainly survives":
    "더 최근 사본이 있으나 보관 위치가 기록되어 있지 않아, 이 사고가 그 사본을 남길지 알 수 없습니다. 표시된 복구 시점은 확실히 남는 쪽, 즉 더 오래된 사본의 것입니다",
  "Record where this copy is kept, by site at least. A repository read from a server looks the same whether it is that server's own disk or a mount at another site, and that difference is the whole question this event asks.":
    "이 사본의 보관 위치를 최소한 사이트 단위로 기록하십시오. 서버에서 읽은 저장소는 그 서버의 자체 디스크든 다른 사이트의 마운트든 똑같이 보이며, 이 사고가 묻는 것이 바로 그 차이입니다.",
  "This group allows no data loss at all, and its standby replicates asynchronously, which can never promise that however small the delay is now":
    "이 그룹은 데이터 손실을 전혀 허용하지 않으나 대기 서버가 비동기 복제이므로, 지금의 지연이 아무리 작더라도 그 목표를 약속할 수 없습니다",
  "Make this standby synchronous, or set a recovery point this group can meet. An asynchronous standby loses whatever the primary had not yet sent, and nothing makes that nothing.":
    "이 대기 서버를 동기 복제로 바꾸거나, 이 그룹이 지킬 수 있는 복구 시점을 지정하십시오. 비동기 대기 서버는 주 서버가 아직 보내지 못한 분량을 잃으며, 그 분량을 0으로 만들 방법은 없습니다.",
  "Nothing in the evidence places this standby's recovery point in time, so how much a failover would lose is not known":
    "증거 가운데 이 대기 서버의 복구 시점을 시간으로 특정하는 것이 없어, 전환 시 얼마나 잃을지 알 수 없습니다",
  "Read the primary's own replay lag for this standby. A byte distance is not a recovery point, and a standby's own figures cannot show it is receiving late: it has applied everything it received either way.":
    "이 대기 서버에 대해 주 서버가 보고하는 재생 지연(replay lag)을 확인하십시오. 바이트 거리는 복구 시점이 아니며, 대기 서버 자신의 수치로는 수신이 늦다는 것을 알 수 없습니다. 어느 쪽이든 받은 것은 모두 적용했기 때문입니다.",
  "This copy records only when it finished, and its tool copies files while they are changing, so the moment a recovery would land on is earlier than the time shown":
    "이 사본에는 끝난 시각만 기록되어 있고, 이 도구는 파일이 바뀌는 동안 복사하므로, 복구가 도달하는 시점은 표시된 시각보다 이릅니다",
  "Record when this copy started. A tool that copies files copies them as they were when it began, so that is the moment a recovery lands on, and nothing here says how long the run took.":
    "이 사본이 시작된 시각을 기록하십시오. 파일을 복사하는 도구는 시작 시점의 파일을 복사하므로 복구는 그 시점에 도달하며, 복사가 얼마나 걸렸는지는 여기에서 알 수 없습니다.",
  "A copy states what it would restore, and what it states does not include the data this source is declared to protect":
    "사본이 복원 대상으로 밝힌 범위에, 이 보호 수단이 보호하도록 선언된 데이터가 포함되어 있지 않습니다",
  "The primary says this standby is not streaming yet, so it is not keeping up whatever its byte counts say":
    "주 서버가 이 대기 서버를 아직 스트리밍 상태가 아니라고 보고하므로, 바이트 수치와 무관하게 따라잡고 있지 않습니다",
  "The newest copy of this source failed its own check":
    "이 보호 수단의 최신 사본이 자체 검증에 실패했습니다",
  "The newest copy is far smaller than the copies before it":
    "최신 사본이 이전 사본들보다 크게 작습니다",
  "A copy of this source does not say when it finished, so it cannot be counted as a recovery point":
    "이 보호 수단의 사본에 끝난 시각이 없어, 복구 시점으로 셀 수 없습니다",
  "A copy of this source failed": "이 보호 수단의 사본 생성이 실패했습니다",
  "No member of this group names a data path, a configuration path or a database, so there was nothing to check for cover":
    "이 그룹의 어떤 구성원도 데이터 경로, 설정 경로, 데이터베이스를 지정하지 않아, 보호 범위를 확인할 대상 자체가 없었습니다",
  "Check that this group holds the members you meant it to, and that their services report their paths. An answer about cover means nothing until something is there to cover.":
    "이 그룹에 의도한 구성원이 들어 있는지, 그리고 해당 서비스가 경로를 보고하는지 확인하세요. 보호할 대상이 있어야 보호 범위에 대한 답도 의미가 있습니다.",
  "The tool listed this source's copies and reported an error about the repository itself alongside them":
    "도구가 이 보호 수단의 사본 목록을 제시하면서, 저장소 자체에 대한 오류도 함께 보고했습니다",
  "Read the error the tool reported. A repository that lists copies and reports a problem is reporting a problem: the list is not an answer to it.":
    "도구가 보고한 오류를 확인하세요. 사본 목록을 제시하면서 문제도 함께 보고하는 저장소는 문제를 보고하고 있는 것이며, 목록이 그 문제에 대한 답은 아닙니다.",
  "WAL archiving is on and has recorded no archived segment for longer than this group allows, which is what a hung archiver and an unwritten database look like alike":
    "WAL 아카이빙이 켜져 있으나 이 그룹이 허용하는 기간보다 오래 아카이브된 세그먼트가 기록되지 않았으며, 이는 아카이버가 멈춘 경우와 아무도 기록하지 않은 데이터베이스가 똑같이 보이는 상태입니다",
  "Check that archive_command still completes, and compare against whether anything has been written to this database. Setting archive_timeout makes an idle primary archive anyway, which is what tells the two apart.":
    "archive_command 가 여전히 정상 완료되는지 확인하고, 이 데이터베이스에 기록된 내용이 있는지와 함께 비교하세요. archive_timeout 을 설정하면 유휴 상태의 주 서버도 아카이빙을 수행하므로, 이것이 둘을 구분하는 방법입니다.",
  "The newest recovery point for this member is dated in the future, so nothing here says how old the newest real one is":
    "이 구성원의 가장 최근 복구 시점이 미래로 기록되어 있어, 실제 최신 복구 시점이 얼마나 오래되었는지는 여기서 알 수 없습니다",
  "Fix the clock on the node that wrote this copy, or on this server. A recovery point dated ahead of now is inside every objective by arithmetic and tells you nothing.":
    "이 사본을 기록한 노드 또는 이 서버의 시각을 바로잡으세요. 현재보다 앞선 시점으로 기록된 복구 시점은 계산상 모든 목표를 만족하므로 아무것도 말해 주지 않습니다.",
  "This source was read and holds no copies at all, so there is nothing whose soundness could be checked":
    "이 보호 수단은 읽혔으나 사본을 하나도 갖고 있지 않아, 건전성을 확인할 대상이 없습니다",
  "Find out why this repository is empty. Whether its copies would restore is a question with no answer here, and the freshness of this group says what the emptiness costs.":
    "이 저장소가 비어 있는 이유를 확인하세요. 사본이 복원되는지는 여기서 답할 수 없는 질문이며, 비어 있다는 사실의 대가는 이 그룹의 최신성 항목이 말해 줍니다.",
  "A copy of this source was read back, the read-back failed, and no copy of it has ever been read back successfully":
    "이 보호 수단의 사본을 되읽어 검증했으나 실패했고, 되읽기에 성공한 사본이 한 번도 없습니다",
  "Treat this repository as holding nothing you can restore until a read-back of it passes. A failed verification is the tool telling you the copy does not restore, which is worse news than never having tried.":
    "되읽기 검증에 성공할 때까지 이 저장소에는 복원 가능한 것이 없다고 보십시오. 검증 실패는 해당 사본이 복원되지 않는다는 도구의 통보이며, 한 번도 시도하지 않은 것보다 나쁜 소식입니다.",
  "The newest usable copy of this source reports no size, so nothing says whether it holds as much as the copies before it":
    "이 보호 수단에서 사용 가능한 최신 사본이 크기를 보고하지 않아, 이전 사본들만큼의 내용을 담고 있는지 알 수 없습니다",
  "Check why the tool reports no size for this copy. A copy of unknown size cannot be compared against the ones before it, which is how a backup that silently stopped including something is caught.":
    "도구가 이 사본의 크기를 보고하지 않는 이유를 확인하세요. 크기를 알 수 없는 사본은 이전 사본들과 비교할 수 없으며, 그 비교가 백업이 조용히 일부를 빠뜨리기 시작한 것을 잡아내는 방법입니다.",
  "This source holds more copies than the agent reported, so the earlier sizes needed to judge the newest one may be among those left out":
    "이 보호 수단은 에이전트가 보고한 것보다 많은 사본을 갖고 있어, 최신 사본을 판단하는 데 필요한 이전 크기들이 누락된 쪽에 있을 수 있습니다",
  "Reduce the retention this source reports, or read the repository directly, if you need the size comparison. This is a limit of what was read, not a finding about the repository.":
    "크기 비교가 필요하다면 이 보호 수단이 보고하는 보존 개수를 줄이거나, 저장소를 직접 확인하세요. 이는 읽어 온 범위의 한계이지 저장소에 대한 판정이 아닙니다.",
  "Nothing records which site this member is at, so nothing can say any copy of it is kept at another one":
    "이 구성원이 어느 사이트에 있는지 기록되어 있지 않아, 그 사본이 다른 사이트에 보관되어 있다고 말할 근거가 없습니다",
  "Record the site of this member's node, and the group's primary site. Until one of them is known, a copy that names its own site cannot be compared against anything.":
    "이 구성원 노드의 사이트와 그룹의 주 사이트를 기록하세요. 둘 중 하나라도 알기 전에는, 사본이 밝힌 사이트를 비교할 대상이 없습니다.",
  "The tool recorded an error against this copy, whatever it recorded as its result":
    "결과값과 무관하게, 도구가 이 사본에 오류를 기록했습니다",
  "Read this copy in the backup tool's own report, where the error was recorded, and take the copy again. Nothing here can tell you what the tool meant by it.":
    "오류가 기록된 백업 도구 자체 보고서에서 이 사본을 확인하고, 사본을 다시 생성하십시오. 도구가 기록한 오류의 의미는 이 화면에서 알 수 없습니다.",
  "A copy's result is a word this product does not recognise, so it says neither that the copy worked nor that it failed":
    "사본의 결과값이 이 제품이 알지 못하는 단어여서, 사본 생성의 성공 여부를 판단할 수 없습니다",
  "A copy of this source holds nothing": "이 보호 수단의 사본에 아무것도 들어 있지 않습니다",
  "A copy of this source is dated later than the node's own clock, so no time on it is trusted":
    "이 보호 수단의 사본 시각이 노드 자신의 시계보다 뒤여서, 그 사본의 시각을 믿을 수 없습니다",
  "This copy is an increment on a full copy that is not there, so it cannot be restored on its own":
    "이 사본은 존재하지 않는 전체 사본에 덧붙인 증분이어서, 그것만으로는 복구할 수 없습니다",
  "This copy is an increment that starts where no copy beside it ends, so the chain it continues has a gap and it restores nothing past that gap":
    "이 사본은 옆의 어느 사본도 끝나지 않는 지점에서 시작하는 증분이어서, 이어 가려는 사슬에 빈 곳이 있으며 그 지점부터는 아무것도 복구하지 못합니다",
  "This standby is not connected to its primary, so it is not following it any more":
    "이 대기 서버가 주 서버에 연결되어 있지 않아, 더 이상 따라가지 않습니다",
  "This standby is a copy of a different database from the one it is meant to protect":
    "이 대기 서버는 지켜야 할 데이터베이스가 아닌, 다른 데이터베이스의 사본입니다",
  "The primary reports no standby by this name": "주 서버는 이 이름의 대기 서버를 보고하지 않습니다",
  "Semi-synchronous replication is switched on for this database and it is waiting for no replica, so a guarantee somebody configured is not being kept and nothing said so":
    "이 데이터베이스에 반동기 복제가 켜져 있으나 어떤 복제본도 기다리지 않고 있어, 누군가 설정해 둔 보장이 지켜지지 않고 있으며 그 사실을 알린 것도 없습니다",
  "Read this database's own error log for the line where it fell back. A source whose replicas stop answering inside the timeout reverts to asynchronous replication by itself, goes on accepting commits, and keeps reporting semi-synchronous replication as enabled for as long as it runs.":
    "이 데이터베이스 자체 오류 로그에서 반동기 복제가 해제된 줄을 확인하십시오. 제한 시간 안에 복제본이 응답하지 않으면 소스 서버는 스스로 비동기 복제로 되돌아가고, 커밋은 계속 받아들이며, 실행되는 내내 반동기 복제가 켜져 있다고 보고합니다.",
  "This database is in a Group Replication group or a Galera cluster and its membership could not be read, so what replicates it is not known":
    "이 데이터베이스는 Group Replication 그룹 또는 Galera 클러스터에 속해 있으나 그 구성원 정보를 읽지 못해, 무엇이 이 데이터베이스를 복제하는지 알 수 없습니다",
  "Grant the monitoring account the reading its membership needs. A member of either is replicated whether or not it has a replica thread, so a reading that found no replica thread must not be taken for a database nobody replicates.":
    "모니터링 계정에 구성원 정보를 읽는 데 필요한 권한을 부여하십시오. 둘 중 어느 쪽의 구성원이든 복제 스레드가 있든 없든 복제되고 있으므로, 복제 스레드를 찾지 못한 측정값을 아무도 복제하지 않는 데이터베이스로 읽어서는 안 됩니다.",
  "This database is a member of a group or cluster and is not in the state that group calls fully joined, so it is neither replicating normally nor absent from the group":
    "이 데이터베이스는 그룹 또는 클러스터의 구성원이면서 그 그룹이 완전히 합류했다고 부르는 상태가 아니어서, 정상적으로 복제되고 있지도 않고 그룹에서 빠져 있지도 않습니다",
  "Read this member's own state on the node. A member that is recovering, donating or partitioned holds some of the data and serves none of it, and rejoining it is a different operation from failing over to it.":
    "노드에서 이 구성원 자신의 상태를 확인하십시오. 복구 중이거나 데이터를 넘겨주는 중이거나 분리된 구성원은 데이터의 일부만 가지고 있으면서 어떤 요청도 처리하지 않으며, 다시 합류시키는 것은 이쪽으로 전환하는 것과 다른 작업입니다.",
  "Every usable copy of this service is on the server that runs it, and nothing says a copy is kept anywhere else":
    "이 서비스의 쓸 수 있는 사본이 모두 서비스가 도는 서버 안에 있고, 다른 곳에 사본을 둔다는 기록이 없습니다",
  "Nothing says a copy of this service is kept at another site":
    "이 서비스의 사본을 다른 사이트에 둔다는 기록이 없습니다",
  "Every copy that says where it is kept names this service's own site":
    "보관 위치가 적힌 사본은 모두 이 서비스 자신의 사이트를 가리킵니다",
  "Nothing has read a copy of this group back, so whether a restore works, and how long it takes, is not known":
    "이 그룹의 사본을 실제로 되살려 본 기록이 없어, 복구가 되는지도 얼마나 걸리는지도 알 수 없습니다",
  "A copy of this group was read back and did not come back: the restore drill failed":
    "이 그룹의 사본을 되살려 봤지만 살아나지 않았습니다. 복구 시험이 실패했습니다",
  "This group's restore drill records did not read back, so what the last drill came to is not known here":
    "이 그룹의 복구 시험 기록을 읽지 못해, 마지막 시험 결과를 여기서 알 수 없습니다",
  "A restore drill left the data it restored on the host, and that data is a copy of real customer data":
    "복구 시험이 되살린 데이터를 호스트에 남겼습니다. 그 데이터는 실제 고객 데이터의 사본입니다",
  "The last restore drill that worked is older than a month, so what it proved is about a setup that may have moved on":
    "마지막으로 성공한 복구 시험이 한 달이 넘었습니다. 그 사이 구성이 바뀌었을 수 있습니다",
  "The last restore drill that worked no longer describes what this group holds now":
    "마지막으로 성공한 복구 시험은 지금 이 그룹의 구성과 맞지 않습니다",
  "Every restore drill that worked ran beside the primary, so nothing says the recovery site can read these copies":
    "성공한 복구 시험이 모두 주 사이트 옆에서만 돌았습니다. 재해복구 사이트에서 이 사본을 읽을 수 있는지는 확인된 바 없습니다",
  "Restoring this group took longer than its own recovery time target, and that is the restore alone":
    "이 그룹을 되살리는 데 목표 복구 시간보다 오래 걸렸습니다. 그것도 되살리기만 한 시간입니다",
  "The restore reached a write-ahead log position the restored database could put no time against":
    "복구가 도달한 WAL 위치에 대해 되살아난 데이터베이스가 시각을 내놓지 못했습니다",
  "Run a restore drill of this group and record it. A copy nobody has read back is not a copy anybody has.":
    "이 그룹의 복구 시험을 한 번 돌리고 기록하세요. 되살려 본 적 없는 사본은 가진 사본이 아닙니다.",
  "Read the drill's own reason and fix what it found before anything else. Every other check here reads what a backup tool said about its own files; this one read a copy back.":
    "다른 무엇보다 먼저 시험이 남긴 사유를 읽고 그 원인을 고치세요. 여기 다른 점검은 백업 도구가 자기 파일에 대해 한 말을 읽은 것이고, 이 점검만 사본을 실제로 되살려 봤습니다.",
  "Check this server's own logs for what failed to read. A record that cannot be read is neither a drill that failed nor one that passed.":
    "이 서버의 로그에서 무엇을 읽지 못했는지 확인하세요. 읽히지 않는 기록은 실패한 시험도, 통과한 시험도 아닙니다.",
  "Remove what the drill restored from that host, and check the drill directory by hand.":
    "그 호스트에서 시험이 되살린 데이터를 지우고, 시험 디렉터리를 직접 확인하세요.",
  "Run a restore drill of this group again.":
    "이 그룹의 복구 시험을 다시 돌리세요.",
  "Run a restore drill against the setup as it is now. A drill is evidence about the version, the tool and the amount of data it ran against.":
    "지금 구성 그대로 복구 시험을 다시 돌리세요. 복구 시험은 그때의 버전·도구·데이터 양에 대한 증거입니다.",
  "Run a restore drill on a host at the recovery site.":
    "재해복구 사이트의 호스트에서 복구 시험을 돌리세요.",
  "Either shorten the restore, or raise the target to one this restore can meet. Deciding, approving, switching over and checking the service all still come after it.":
    "되살리는 시간을 줄이거나, 이 복구가 지킬 수 있는 목표로 바꾸세요. 판단·승인·전환·서비스 확인은 그 뒤에 따로 옵니다.",
  "Nothing is wrong on the host. Read this beside the freshness check: the drill proves the copy restores, and the recovery point comes from the backup's own records.":
    "호스트에 잘못된 것은 없습니다. 최신성 점검과 함께 읽으세요. 시험은 사본이 되살아난다는 것을 증명하고, 복구 시점은 백업 자신의 기록에서 옵니다.",
  // What to do about each.
  "Update the agent on this node to one that reads what protects it.":
    "이 노드의 에이전트를 보호 수단을 읽는 버전으로 올리세요.",
  "Wait for this node's next report, or check its agent is running.":
    "이 노드의 다음 보고를 기다리거나, 에이전트가 떠 있는지 확인하세요.",
  "Check the agent on this node is running and reaching the server.":
    "이 노드의 에이전트가 떠 있고 서버에 닿는지 확인하세요.",
  "Bring this node's agent back online.": "이 노드의 에이전트를 다시 온라인으로 만드세요.",
  "Put this node's clock back in step with the server's.":
    "이 노드의 시계를 서버 시계에 맞추세요.",
  "Write the protection declaration file on this node.":
    "이 노드에 보호 선언 파일을 쓰세요.",
  "Let only root write the protection declaration file on this node.":
    "이 노드의 보호 선언 파일은 root만 쓸 수 있게 하세요.",
  "Fix the protection declaration file on this node so it can be read.":
    "이 노드의 보호 선언 파일을 읽을 수 있게 고치세요.",
  "Check the tool named here runs on this node and records what it did.":
    "여기에 적힌 도구가 이 노드에서 돌고, 수행 결과를 남기는지 확인하세요.",
  "Read the reason below on the node, and make this source readable.":
    "아래 사유를 노드에서 확인하고, 이 보호 수단을 읽을 수 있게 하세요.",
  "Check the agent on this node is running and reading its services.":
    "이 노드의 에이전트가 떠 있고 서비스 목록을 읽는지 확인하세요.",
  "Move this group to a version of its standard this server defines.":
    "이 그룹을 이 서버가 정의하는 기준 버전으로 옮기세요.",
  "Record what protects this group's data: a backup, a replica, or something outside KloudView.":
    "이 그룹의 데이터를 지키는 수단을 적어 두세요. 백업, 복제본, 또는 KloudView 밖의 수단입니다.",
  "Cover this path with a backup or a replica, and record it on the group.":
    "이 경로를 백업이나 복제본으로 덮고, 그룹에 적어 두세요.",
  "Cover this configuration path with a backup, and record it on the group.":
    "이 설정 경로를 백업으로 덮고, 그룹에 적어 두세요.",
  "Say where this service keeps its data, on the service or on the group.":
    "이 서비스가 데이터를 어디에 두는지 서비스나 그룹에 적어 두세요.",
  "Check this service still exists on the node, or take it out of the group.":
    "이 서비스가 노드에 아직 있는지 확인하거나, 그룹에서 빼세요.",
  "Add a backup of this service, so there is a copy a deletion does not reach.":
    "이 서비스의 백업을 더해, 삭제가 닿지 않는 사본을 두세요.",
  "Record how this cover is checked, or add one KloudView can read.":
    "이 보호 수단을 어떻게 점검하는지 적어 두거나, KloudView가 읽을 수 있는 수단을 더하세요.",
  "Set this group's recovery point.": "이 그룹의 복구 목표 시점을 정하세요.",
  "Make a copy of this service's data, and check that it finished.":
    "이 서비스의 데이터를 사본으로 만들고, 끝까지 완료됐는지 확인하세요.",
  "Copy this service's data more often, or loosen the group's recovery point to what is actually met.":
    "이 서비스의 데이터를 더 자주 사본으로 만들거나, 그룹의 복구 목표 시점을 실제로 지켜지는 값으로 늦추세요.",
  "Turn on write-ahead log archiving for this database.":
    "이 데이터베이스의 WAL 보관을 켜세요.",
  "Read the archive command's own error on the node, and fix it.":
    "노드에서 보관 명령이 남긴 오류를 읽고 고치세요.",
  "Check write-ahead log archiving is working on this database and is reported here.":
    "이 데이터베이스의 WAL 보관이 동작하고, 그 결과가 여기까지 보고되는지 확인하세요.",
  "Verify a copy of this source, and keep the record of it.":
    "이 보호 수단의 사본을 검증하고, 그 기록을 남기세요.",
  "Verify a copy of this source again and record the result. A copy that restored a year ago is not evidence that today's copy restores.":
    "이 보호 수단의 사본을 다시 검증하고 결과를 기록하세요. 1년 전에 복원된 사본은 오늘의 사본이 복원된다는 증거가 아닙니다.",
  "Check whether this backup is still running. Its own declaration says how often it should write a result, and it has not written one inside that window.":
    "이 백업이 아직 실행 중인지 확인하세요. 결과를 얼마나 자주 기록해야 하는지는 이 백업의 선언에 적혀 있으며, 그 주기 안에 결과가 기록되지 않았습니다.",
  "Point this source at the data it is declared to protect, or correct what the group says it covers. The tool is restoring something else than the group believes.":
    "이 보호 수단이 보호하도록 선언된 데이터를 가리키게 하거나, 그룹에 적힌 보호 범위를 바로잡으세요. 도구가 복원하는 대상이 그룹이 알고 있는 것과 다릅니다.",
  "Wait for the standby to reach streaming, and read its own log if it does not. A standby still starting up or catching up can report nothing behind while holding none of the recent data.":
    "대기 서버가 스트리밍 상태에 이를 때까지 기다리고, 그렇지 않으면 해당 서버의 로그를 확인하세요. 아직 기동 중이거나 따라잡는 중인 대기 서버는 최근 데이터를 전혀 갖고 있지 않으면서도 밀린 양이 없다고 보고할 수 있습니다.",
  "Read this source's own log on the node, and make a copy that passes.":
    "노드에서 이 보호 수단의 로그를 읽고, 검증을 통과하는 사본을 만드세요.",
  "Check what this source copied, and whether it is still copying everything.":
    "이 보호 수단이 무엇을 복사했는지, 아직 전부 복사하고 있는지 확인하세요.",
  "Check this source records when each copy finished.":
    "이 보호 수단이 사본이 끝난 시각을 남기는지 확인하세요.",
  "Write one of succeeded, success or ok for a copy that worked, or failed, failure, fail, error, aborted, cancelled, canceled, timeout or timed-out for one that did not. Your backup tool's own word is yours to choose, and this product reads these.":
    "생성에 성공한 사본에는 succeeded, success, ok 중 하나를, 실패한 사본에는 failed, failure, fail, error, aborted, cancelled, canceled, timeout, timed-out 중 하나를 기록하십시오. 백업 도구가 쓰는 단어는 직접 정하시면 되고, 이 제품은 이 단어들을 읽습니다.",
  "Read this source's own log on the node, and make a copy that finishes.":
    "노드에서 이 보호 수단의 로그를 읽고, 끝까지 완료되는 사본을 만드세요.",
  "Check this source is copying what it is meant to.":
    "이 보호 수단이 지켜야 할 대상을 실제로 복사하는지 확인하세요.",
  "Put this node's clock back in step, then make a copy.":
    "이 노드의 시계를 맞춘 뒤 사본을 만드세요.",
  "Make a full copy of this source, so the increments have a base.":
    "이 보호 수단의 전체 사본을 만들어, 증분이 기준으로 삼을 사본을 두세요.",
  "Make a full copy of this source, and find out what removed the copies in between. An increment is applied to its base and to every increment after it, in order, so one copy missing from the middle stops the restore there.":
    "이 보호 수단의 전체 사본을 만들고, 중간의 사본들이 무엇 때문에 사라졌는지 확인하세요. 증분은 기준 사본과 그 뒤의 모든 증분에 순서대로 적용되므로, 중간에서 사본 하나가 빠지면 복구는 그 지점에서 멈춥니다.",
  "Reconnect this standby to its primary.": "이 대기 서버를 주 서버에 다시 연결하세요.",
  "Rebuild this standby from the primary it is meant to protect.":
    "이 대기 서버를 지켜야 할 주 서버에서 다시 구성하세요.",
  "Check this standby's name on the primary, and record it as the primary names it.":
    "주 서버에서 이 대기 서버의 이름을 확인하고, 주 서버가 부르는 이름으로 적어 두세요.",
  "Keep a copy off this server, and record where it is kept.":
    "이 서버 밖에 사본을 두고, 어디에 두는지 적어 두세요.",
  "Keep a copy at another site, and record where it is kept.":
    "다른 사이트에 사본을 두고, 어디에 두는지 적어 두세요.",
  "Keep a copy at a site the same disaster would not reach, and record where it is kept.":
    "같은 재해가 닿지 않는 사이트에 사본을 두고, 어디에 두는지 적어 두세요.",
  "Run the recovery drill this group's standard asks for, and record what happened.":
    "이 그룹의 기준이 요구하는 복구 훈련을 수행하고, 그 결과를 기록하세요.",
  // What this product cannot answer yet. Listed on every group, never passed.
  "Whether a copy can be deleted or expired early is not read yet.":
    "사본이 일찍 삭제되거나 만료될 수 있는지는 아직 읽지 않습니다.",
  "Whether the key a copy was encrypted with still exists and is held somewhere the disaster would not take is not read yet.":
    "사본을 암호화한 키가 아직 있는지, 그 키를 재해가 닿지 않는 곳에 두고 있는지는 아직 읽지 않습니다.",
  "Whether the recovery site has the capacity to run these services is not read yet.":
    "복구 사이트가 이 서비스들을 돌릴 용량이 있는지는 아직 읽지 않습니다.",
  "Whether the recovery side's configuration still matches the primary's is not read yet.":
    "복구 측 설정이 주 측과 아직 일치하는지는 아직 읽지 않습니다.",
  "Whether the failover itself works — addresses, DNS, routing — is not read yet.":
    "전환 자체가 동작하는지는(주소, DNS, 라우팅) 아직 읽지 않습니다.",
  // The daily DR sheet: the snapshot days, one day, and the two dialogs.
  "One snapshot a day of every protection group's recovery readiness":
    "모든 보호 그룹의 복구 준비 상태를 하루에 한 번 찍어 둔 기록입니다",
  "+ Generate DR sheet": "+ 재해복구 점검표 생성",
  "Generate DR sheet": "재해복구 점검표 생성",
  "Confirm DR sheet": "재해복구 점검표 확인",
  "Snapshot days": "기록 날짜 목록",
  "Snapshot day": "기록 날짜",
  "SNAPSHOT DAY": "기록 날짜",
  "No day has been snapshotted yet": "아직 기록된 날짜가 없습니다",
  "Groups judged": "판정한 그룹 수",
  "Groups judged on this day": "이 날짜에 판정한 그룹",
  Taken: "생성 시각",
  "A day already confirmed is never rewritten.": "이미 확인된 날짜는 다시 쓰이지 않습니다.",
  "This day covers protection groups outside your scope, so it cannot be signed off here":
    "이 날짜에는 권한 범위 밖의 보호 그룹이 포함되어 있어 여기서 확인할 수 없습니다",
  "This day could not be judged, so it carries no groups. Generate it again once the reason below is dealt with.":
    "이 날짜는 판정할 수 없어 그룹이 없습니다. 아래 사유를 해결한 뒤 다시 생성하세요.",
  "The DR sheet changed": "재해복구 점검표가 변경되었습니다",
  "This day was taken again while it was open. The sheet has been read again; read it and confirm.":
    "이 날짜는 열려 있는 동안 다시 생성되었습니다. 점검표를 다시 불러왔으니 내용을 읽고 다시 확인하세요.",
  "DR sheets refresh failed": "재해복구 점검표 목록 갱신 실패",
  "DR sheet not found": "재해복구 점검표를 찾을 수 없음",
  "DR sheet lookup failed": "재해복구 점검표 조회 실패",

  // Fragments split across inline <b>/<span> tags (each is its own text node)
  "healthy ·": "정상 ·",
  "warn ·": "경고 ·",
  crit: "심각",
  "API connected": "API 연결됨",
  "API offline": "API 오프라인",

  // Runbook runs: a written procedure being carried out step by step. The
  // words an operator reads during an incident, so they are plain in both
  // languages and say what happened rather than naming a token.
  Runs: "절차 실행",
  "Procedures carried out step by step, with a stop button on every live run":
    "작성된 절차를 단계별로 수행합니다. 진행 중인 실행에는 항상 중단 버튼이 있습니다",
  Procedure: "절차",
  PROCEDURE: "절차",
  "Procedure version": "절차 버전",
  Targets: "대상",
  Started: "시작",
  Finished: "종료",
  Deadline: "기한",
  Step: "단계",
  Decision: "판단",
  "In their own words": "본인이 적은 내용",
  Open: "열기",
  "No runs": "실행이 없습니다",
  "This procedure has no steps": "이 절차에는 단계가 없습니다",
  "Reading this run…": "이 실행을 읽는 중…",
  "Where this run stands": "지금 어디까지 진행됐는지",
  "Why this run is needed": "이 실행이 필요한 이유",
  // A restore drill restores real customer data. 전자금융감독규정
  // 제13조제1항제8호 forbids using it in a test and 제13조제1항제7호 obliges the
  // backup to be verified; which of the two a drill is, is the institution's
  // reading of the rule and its regulator's, and this product asks rather than
  // decides. The rule itself is not here -- it is a paragraph, written out in
  // both languages in runbook-runs.js, because a dictionary of words is the
  // wrong place for a quotation somebody is held to.
  "CUSTOMER DATA": "이용자 정보",
  "This restores a copy of real customer data": "실제 이용자 정보의 사본을 복원합니다",
  "On what basis is this drill allowed?": "이 훈련이 허용되는 근거는 무엇입니까?",
  "Basis for restoring customer data (제13조제1항제8호)": "이용자 정보 복원 근거 (제13조제1항제8호)",
  "No basis for restoring customer data was recorded (제13조제1항제8호)":
    "이용자 정보 복원 근거가 기록되지 않았습니다 (제13조제1항제8호)",
  // Run states.
  "Waiting for approval": "승인 대기 중",
  Waiting: "대기 중",
  "Needs a person": "사람이 처리해야 함",
  Stopped: "중단됨",
  // Step states.
  "Not started": "시작 전",
  "Sent to the agent": "에이전트로 전달됨",
  Skipped: "건너뜀",
  "No answer": "응답 없음",
  Undone: "되돌림",
  // Step kinds.
  Wait: "대기",
  Check: "확인",
  Approval: "승인",
  Branch: "분기",
  Notify: "알림",
  // What happens if the step that is running goes wrong.
  "If this step fails": "이 단계가 실패하면",
  "Stop and hand over to a person": "중단하고 사람에게 넘김",
  "Stop the run and do nothing else": "실행을 중단하고 그 밖의 조치는 하지 않음",
  "Undo the steps already done": "이미 끝난 단계를 되돌림",
  // What the step is to the reader right now.
  "Happening now": "지금 진행 중",
  "Needs you": "조치 필요",
  // Stopping.
  "Stop the run": "실행 중단",
  "Stop this run": "이 실행을 중단",
  "This stops the run where it is. Steps already done are not undone, and the run cannot be restarted.":
    "실행을 지금 상태에서 중단합니다. 이미 끝난 단계는 되돌리지 않으며, 중단한 실행은 다시 시작할 수 없습니다.",
  "Say why this run is being stopped": "이 실행을 중단하는 사유를 입력하세요",
  "Stopped by": "중단한 사람",
  "Steps already done were not undone. Each step below says where it was left.":
    "이미 끝난 단계는 되돌리지 않았습니다. 아래 각 단계에 어디까지 진행됐는지 적혀 있습니다.",
  // A check resting until a reading taken after the action before it lands.
  // Not "running": no request is out to the host and nobody need act.
  "Waiting for a new reading": "새 점검 결과를 기다리는 중",
  "Waiting for": "기다리는 대상",
  "What this check waits for": "이 확인이 기다리는 것",
  "A reading taken after the step before it": "앞 단계 이후에 수집된 점검 결과",
  // A run the engine handed over: it could not tell whether the host was
  // touched, so a person records what they found and chooses.
  "A person has to decide": "사람이 판단해야 합니다",
  "The engine recorded nothing about how this step ended.":
    "이 단계가 어떻게 끝났는지 엔진에 기록된 내용이 없습니다.",
  "Carry on from the next step": "다음 단계부터 계속 진행",
  "Run this step on the host again": "이 단계를 호스트에서 다시 실행",
  "Record this and stop the run": "확인한 내용을 기록하고 실행 중단",
  "The step did take effect. Nothing more is sent to the host for it, and the run carries on from the next step.":
    "이 단계는 실제로 적용됐습니다. 이 단계로 호스트에 더 보내는 것은 없으며, 실행은 다음 단계부터 계속됩니다.",
  "The step did not take effect. The action is sent to the host a second time, under a new key, so it really does run again.":
    "이 단계는 적용되지 않았습니다. 새 키로 호스트에 작업을 한 번 더 보내므로, 실제로 다시 실행됩니다.",
  "Record what you found": "확인한 내용 기록",
  "WHAT YOU FOUND": "확인한 내용",
  "Say what you found on the host": "호스트에서 확인한 내용을 입력하세요",
  "Say what you found before this is recorded": "기록하기 전에 확인한 내용을 입력하세요",
  "EXTEND BY (SECONDS)": "연장 시간(초)",
  "This run has passed its time limit, so it needs more time before it can go on. No run may go past four hours from when it started.":
    "이 실행은 제한 시간을 넘겼으므로, 계속하려면 시간을 더 주어야 합니다. 어떤 실행도 시작 후 4시간을 넘길 수 없습니다.",
  // Approving.
  "Approve this run": "이 실행을 승인",
  "Approval expires": "승인 만료",
  "Say why this run is approved": "이 실행을 승인하는 사유를 입력하세요",
  // Asking for a run, and the dry run that shows what one would do.
  "+ Request a run": "+ 실행 요청",
  "Request a run": "실행 요청",
  "Dry run": "모의 실행",
  "Show the plan": "계획 보기",
  "What this run would do": "이 실행이 하게 될 일",
  "Nothing has been started. Request the run to carry it out.":
    "아직 아무것도 시작하지 않았습니다. 실제로 수행하려면 실행을 요청하세요.",
  "What would be checked": "확인할 내용",
  "Would be refused": "거부될 항목",
  "Nothing would be refused.": "거부될 항목은 없습니다.",
  // What a reader scoped to part of the fleet is not shown.
  "Parts hidden": "일부 숨김",
  "Targets outside your scope": "권한 밖의 대상",
  "Parts of this record are hidden from you, so what is below is not the whole run.":
    "이 기록의 일부는 권한 밖이라 보이지 않습니다. 아래 내용이 실행 전체는 아닙니다.",
  // Toasts this view raises.
  "Nothing to run": "실행할 것이 없습니다",
  "No agent is connected to carry a procedure out on.":
    "절차를 수행할 수 있는 연결된 에이전트가 없습니다.",
  "No procedure has been written for this console to carry out.":
    "이 콘솔이 수행할 절차가 아직 작성되지 않았습니다.",
  "Run not found": "실행을 찾을 수 없음",
  "Run lookup failed": "실행 조회 실패",

  // Service recovery: what is wrong with one service, the procedure offered for
  // it, and the record the recovery leaves behind. A bank operator reads these
  // at three in the morning, so every one of them says the thing plainly
  // rather than naming a token.
  "Recover this service": "이 서비스 복구",
  "What is wrong": "무엇이 잘못됐는지",
  "In one sentence": "한 줄 요약",
  "What could not be read": "읽지 못한 것",
  // The seven verdicts.
  "Restarting over and over": "계속 재시작 중",
  "Something it needs is down": "필요한 구성 요소가 내려가 있음",
  "The node is out of disk or memory": "노드의 디스크나 메모리가 바닥남",
  "Not known": "알 수 없음",
  // The evidence a verdict rests on.
  "What was read": "읽은 항목",
  "What it said": "읽은 내용",
  "Where it came from": "출처",
  "When it was read": "읽은 시각",
  "No fact was recorded for this verdict": "이 판정의 근거가 기록되지 않았습니다",
  "What systemd says it is doing": "systemd가 보고한 상태",
  "What systemd recorded for the last run": "systemd가 마지막 실행에 대해 기록한 결과",
  "How many times systemd restarted it": "systemd가 재시작한 횟수",
  "Since when it has been up": "올라와 있던 시작 시각",
  "Since when it has been down": "내려가 있던 시작 시각",
  "Whether the unit is enabled": "유닛 활성화 여부",
  "A service it needs": "이 서비스가 필요로 하는 서비스",
  "A mount it needs": "이 서비스가 필요로 하는 마운트",
  "Disk space": "디스크 공간",
  "Disk inodes": "디스크 아이노드",
  "How old this node's service list is": "이 노드 서비스 목록의 수집 경과 시간",
  "When this node last reported": "이 노드가 마지막으로 보고한 시각",
  "A service that was here and is gone": "있다가 사라진 서비스",
  "This node does not list this service": "이 노드는 이 서비스를 보고하지 않습니다",
  "What a container row cannot say": "컨테이너 항목이 알려 줄 수 없는 것",
  "An operator confirmed this service": "운영자가 확인한 서비스",
  "This node's service list": "이 노드의 서비스 목록",
  "A reading from this node": "이 노드의 측정값",
  "The server's own observation": "서버가 직접 관측한 값",
  "Somebody confirmed it": "사람이 확인한 내용",
  // Two clocks. A node's own time is labelled as the node's, always.
  "The node's own clock": "노드 자체 시계 기준",
  "Down since, by the node's own clock": "내려간 시각(노드 자체 시계 기준)",
  "systemd reports no time for this": "systemd가 이 시각을 보고하지 않습니다",
  // What the service needs.
  "What this service needs": "이 서비스가 필요로 하는 것",
  "What it needs": "필요로 하는 것",
  "Where to start": "복구 순서",
  "Recover this one first": "이것부터 복구",
  Mount: "마운트",
  Mounted: "마운트됨",
  "Not mounted": "마운트되지 않음",
  "Dependencies this procedure does not check": "이 절차가 확인하지 않는 의존 대상",
  "This procedure checks the first four. The rest are listed above, and each can be recovered on its own.":
    "이 절차는 앞의 네 개만 확인합니다. 나머지는 위 목록에 있으며, 각각 따로 복구할 수 있습니다.",
  // The host's own allow list. Unknown is not "no".
  "Restarting this service on this host": "이 호스트에서 이 서비스 재시작",
  "This host allows this service to be restarted": "이 호스트는 이 서비스의 재시작을 허용합니다",
  "This host does not allow this service to be restarted": "이 호스트는 이 서비스의 재시작을 허용하지 않습니다",
  "This agent did not say which services it allows, which is not the same as no":
    "이 에이전트는 허용 서비스 목록을 보고하지 않았습니다. 이는 '허용하지 않음'과 다릅니다",
  "The agent's own setting": "에이전트 설정 이름",
  "Allowed on this host today": "현재 이 호스트가 허용하는 서비스",
  "PUT THIS LINE IN THE AGENT'S ENVIRONMENT FILE": "에이전트 환경 파일에 넣을 설정 줄",
  "Put it on the host, restart the agent, and ask again. Nothing in this console can widen a host's allow list.":
    "호스트에 적용하고 에이전트를 재시작한 뒤 다시 요청하세요. 이 콘솔은 호스트의 허용 목록을 넓힐 수 없습니다.",
  // A database needs a second look, and what cannot be read is said in words.
  "Restarting a database needs a second look": "데이터베이스 재시작은 한 번 더 확인해야 합니다",
  Database: "데이터베이스",
  "Where its data is": "데이터 위치",
  "The data directory of this database was not found": "이 데이터베이스의 데이터 디렉터리를 찾지 못했습니다",
  "The site this node is in": "이 노드가 속한 사이트",
  "Primary site": "주 사이트",
  "Recovery site": "복구 사이트",
  "Confirmed by an operator": "운영자 확인 여부",
  Yes: "예",
  "What this product cannot read about this database":
    "이 제품이 이 데이터베이스에 대해 읽지 못하는 것",
  "Whether this server is a replica of another one is not read, and restarting a replica can leave it behind.":
    "이 서버가 다른 서버의 복제본인지는 읽지 않습니다. 복제본을 재시작하면 복제가 뒤처질 수 있습니다.",
  "Whether this server is replaying its log is not read, and restarting a server mid-recovery can lengthen the outage.":
    "이 서버가 로그를 재적용 중인지는 읽지 않습니다. 복구 중인 서버를 재시작하면 장애가 길어질 수 있습니다.",
  "Whether this server is one member of a cluster or protection group is not read, and restarting one member can fail the group over.":
    "이 서버가 클러스터나 보호 그룹의 한 구성원인지는 읽지 않습니다. 구성원 하나를 재시작하면 그룹이 전환될 수 있습니다.",
  // The procedure, read in full before any of it runs.
  "This service is running, so there is nothing to recover.":
    "이 서비스는 실행 중이므로 복구할 것이 없습니다.",
  "What this node reports is missing or too old to act on, so nothing is offered. Nothing may be done about a service nobody can see.":
    "이 노드가 보고한 내용이 없거나 너무 오래되어 조치할 수 없으므로 절차를 제시하지 않습니다. 보이지 않는 서비스에는 아무 조치도 할 수 없습니다.",
  "No built-in procedure fits this verdict, so nothing is offered.":
    "이 판정에 맞는 기본 절차가 없으므로 제시할 절차가 없습니다.",
  "The service's state must be": "서비스 상태가 다음이어야 함",
  "It must have stayed up for": "다음 시간 동안 계속 올라와 있어야 함",
  "Something must be listening on port": "다음 포트에서 수신 대기해야 함",
  "A reading must be": "측정값이 다음 조건이어야 함",
  "This node must be reporting": "이 노드가 보고 중이어야 함",
  "How this check is read": "이 확인을 읽는 방식",
  "The opposite of what it names": "명시된 내용의 반대",
  "Log source": "로그 출처",
  Priority: "우선순위",
  "Logs from": "로그 수집 시작 시각",
  "Lines at most": "최대 줄 수",
  // What a privileged action is told to act on. Each names an entry in the
  // host's own declaration, not an address or a connection string.
  "Cluster system identifier": "클러스터 시스템 식별자",
  "Least write-ahead log it must have received": "최소한 수신해야 하는 WAL 위치",
  "Address entry": "주소 항목",
  "It must stay up for": "유지되어야 하는 시간",
  "WHY THIS RECOVERY IS NEEDED": "이 복구가 필요한 이유",
  "Why this recovery is needed": "이 복구가 필요한 이유를 입력하세요",
  "Request this recovery": "이 복구 요청",
  "Copy as an editable procedure": "수정 가능한 절차로 복사",
  "Opening this screen starts nothing. Nothing reaches the host until the recovery is requested and approved.":
    "이 화면을 여는 것만으로는 아무것도 시작되지 않습니다. 복구를 요청하고 승인하기 전에는 호스트에 아무것도 전달되지 않습니다.",
  // The run's own page, and the record it leaves behind.
  "What this recovery is about": "이 복구가 무엇에 대한 것인지",
  "This is what the product read when this recovery was asked for. It is not read again, so it is not what the service is doing now.":
    "이 복구를 요청할 당시에 제품이 읽은 내용입니다. 다시 읽지 않으므로, 지금 서비스의 상태와는 다를 수 있습니다.",
  "Recovery record": "복구 기록",
  "Is it known?": "확인 가능 여부",
  Measured: "측정됨",
  "Cannot be known": "알 수 없음(원리상)",
  "The record does not say": "기록에 없음",
  "When the failure began": "장애가 시작된 시각",
  "Down since": "내려간 시각",
  "Failure seen": "장애를 확인한 시각",
  "Recovery requested": "복구 요청 시각",
  "First action sent to the host": "호스트에 첫 작업을 보낸 시각",
  "Recovery proven": "복구가 입증된 시각",
  "Why it was approved": "승인 사유",
  "What it was": "단계 이름",
  "What it recorded": "기록된 내용",
  "Download the record": "기록 내려받기",
  // Toasts this screen raises.
  "Recovery proposal failed": "복구 제안 조회 실패",
  "Say why this recovery is needed": "복구 사유를 입력하세요",
  "A recovery is a written procedure and a reason. Say why before asking for one.":
    "복구는 작성된 절차와 사유로 이루어집니다. 요청하기 전에 사유를 입력하세요.",
  "Procedure copied": "절차를 복사했습니다",
  "The steps were copied into a procedure you can edit. Nothing was started.":
    "단계를 수정 가능한 절차로 복사했습니다. 실행은 시작되지 않았습니다.",
  "Nothing to copy": "복사할 것이 없습니다",
  "No procedure was offered for this service, so there is nothing to copy.":
    "이 서비스에 제시된 절차가 없으므로 복사할 것이 없습니다.",

  // ---- Power fencing: a server's management controller, what cutting its
  // power proved, and what two people's word amounts to. ----
  //
  // The four answers keep their own brackets in Korean too: the bracket shape
  // is one of the four signals that tell them apart, and a reader who sees no
  // colour reads the same difference in either language.
  "Power fencing": "전원 차단 제어",
  "Each server's management controller: read its power, cut it when a recovery needs it, and say honestly what that proved":
    "서버마다의 관리 제어기: 전원 상태를 읽고, 복구에 필요하면 전원을 끊고, 그것이 무엇을 증명했는지 그대로 말합니다",
  "Cutting a server's power is the one action here that cannot be taken back":
    "서버 전원 차단은 이 화면에서 되돌릴 수 없는 유일한 작업입니다",
  "A fence is proven only when the controller belongs to this server, it reported the power off twice, and the server itself has stopped reporting. Anything short of that is not known.":
    "차단이 증명되려면 제어기가 이 서버의 것임이 확인되고, 전원이 꺼졌다고 두 번 보고하고, 서버 자신도 보고를 멈춰야 합니다. 그에 못 미치면 모두 알 수 없음입니다.",
  "Management controllers": "관리 제어기",
  "No management controller is recorded": "등록된 관리 제어기가 없습니다",
  "Servers with no management controller recorded": "관리 제어기가 등록되지 않은 서버",
  "Every server this console can see has one recorded":
    "이 콘솔에서 보이는 모든 서버에 제어기가 등록되어 있습니다",
  "A server with no controller recorded cannot have its power cut from here. What is left for it is two people going to look, which is recorded as attested and never as proven.":
    "제어기가 등록되지 않은 서버는 여기서 전원을 끊을 수 없습니다. 남는 방법은 두 사람이 직접 확인하는 것이며, 그것은 사람 확인으로 기록될 뿐 증명으로는 기록되지 않습니다.",
  "Record a controller": "제어기 등록",
  "+ Record a controller": "+ 제어기 등록",
  "Record it": "등록",
  "Record a management controller": "관리 제어기 등록",
  "Edit this management controller": "관리 제어기 수정",
  "Delete this management controller": "관리 제어기 삭제",
  "This removes what is recorded about this server's management controller. Its power can no longer be read or cut from here until one is recorded again. Nothing is sent to the controller and nothing about the server changes.":
    "이 서버의 관리 제어기에 대해 기록된 내용을 삭제합니다. 다시 등록하기 전까지는 여기서 전원을 읽거나 끊을 수 없습니다. 제어기에는 아무것도 전송하지 않으며 서버 자체는 달라지지 않습니다.",
  // What is recorded about a controller.
  Server: "서버",
  Note: "비고",
  "Where it is": "위치",
  "Files it names": "참조하는 파일",
  Certificate: "인증서",
  "Redfish, acted on": "Redfish(전원을 조작함)",
  "IPMI, recorded and never acted on": "IPMI(기록만 하고 조작하지 않음)",
  "This server reads and changes the power through this controller.":
    "이 서버는 이 제어기를 통해 전원을 읽고 변경합니다.",
  "This server never sends anything to this controller. It is recorded so the gap is on a screen.":
    "이 서버는 이 제어기에 아무것도 보내지 않습니다. 빈틈이 화면에 드러나도록 기록만 해 둡니다.",
  "Checked against a named authority": "지정한 인증기관으로 검증",
  "One pinned certificate and no other": "고정한 인증서 하나만 허용",
  "The certificate is checked against the authority named below, and the name is checked against the certificate.":
    "아래에 지정한 인증기관으로 인증서를 검증하고, 인증서에 적힌 이름도 함께 검증합니다.",
  "Exactly one certificate is accepted. A controller's certificate is usually self-signed and carries a name nobody reaches it by, which is what a pin is for.":
    "인증서 하나만 허용합니다. 제어기의 인증서는 대개 자체 서명이고 아무도 그 이름으로 접속하지 않기 때문에, 고정이 필요합니다.",
  "Every controller's certificate is checked. There is no way to record one that is not, and nothing on this screen turns the check off.":
    "모든 제어기의 인증서를 검증합니다. 검증하지 않는 제어기를 등록할 방법은 없으며, 이 화면의 어떤 항목도 검증을 끄지 않습니다.",
  "Authority file": "인증기관 파일",
  "Credential file": "자격 증명 파일",
  "Pinned certificate": "고정한 인증서",
  "Name on the certificate": "인증서에 적힌 이름",
  "This server can read this file": "이 서버가 이 파일을 읽을 수 있습니다",
  "This server cannot read this file": "이 서버가 이 파일을 읽을 수 없습니다",
  "These are file names in the credential directory on the KloudView server's own host. The login itself never passes through this screen, this console, or the server's answers.":
    "KloudView 서버 호스트의 자격 증명 디렉터리에 있는 파일 이름입니다. 로그인 정보 자체는 이 화면에도, 이 콘솔에도, 서버의 응답에도 절대 실리지 않습니다.",
  // The form.
  SERVER: "서버",
  ADDRESS: "주소",
  SYSTEM: "시스템",
  "HOW THE CERTIFICATE IS CHECKED": "인증서 검증 방식",
  "AUTHORITY FILE": "인증기관 파일",
  "NAME ON THE CERTIFICATE": "인증서에 적힌 이름",
  "PINNED CERTIFICATE": "고정한 인증서",
  "CREDENTIAL FILE": "자격 증명 파일",
  "A controller is recorded against the one server it sits beside. A controller that answers on the server's own address is the server, and cutting its power through itself is not fencing.":
    "제어기는 바로 옆에 있는 서버 하나에 등록합니다. 서버 자신의 주소로 응답하는 제어기는 곧 그 서버이며, 서버를 통해 그 서버의 전원을 끊는 것은 차단이 아닙니다.",
  "The controller's own host or address, with an optional port and nothing else. A scheme, a path or a space is refused.":
    "제어기 자신의 호스트나 주소이며, 포트는 선택입니다. 그 밖의 것은 적지 않습니다. 스킴·경로·공백은 거부됩니다.",
  "Which system of this controller's to act on. Leave it empty for a controller with exactly one, which is every rack server.":
    "이 제어기의 어느 시스템을 대상으로 할지입니다. 시스템이 하나뿐인 제어기(랙 서버는 모두 그렇습니다)는 비워 둡니다.",
  "The name of the authority's certificate in the credential directory, for a controller checked against a named authority.":
    "지정한 인증기관으로 검증하는 제어기를 위해, 자격 증명 디렉터리에 있는 인증기관 인증서의 파일 이름입니다.",
  "Only where the name on the certificate is not the address above.":
    "인증서에 적힌 이름이 위 주소와 다를 때만 입력합니다.",
  "The digest of the one certificate accepted, for a pinned controller. A digest is public: it is not a secret and nothing here asks for one.":
    "고정 방식 제어기에서 허용할 인증서 하나의 해시값입니다. 해시값은 공개 정보이며 비밀이 아닙니다. 이 화면은 비밀을 묻지 않습니다.",
  // The four answers, each with its own word and its own brackets.
  "Reported off by its controller": "제어기가 꺼졌다고 보고함",
  "Attested by people": "사람이 확인함",
  Refused: "거부됨",
  "Powered on": "전원 켜짐",
  "[CONTROLLER SAYS OFF]": "[제어기 보고: 꺼짐]",
  "{CONTROLLER SAYS OFF}": "{제어기 보고: 꺼짐}",
  "(ATTESTED, NOT PROVEN)": "(사람 확인, 증명 아님)",
  "<NOT KNOWN>": "<알 수 없음>",
  "{REFUSED}": "{거부됨}",
  "/POWERED ON/": "/전원 켜짐/",
  "The controller reported the power off twice and this server went quiet. Nothing read the server itself. This is the only answer a replacement may start on.":
    "제어기가 전원이 꺼졌다고 두 번 보고했고 이 서버의 보고도 멈췄습니다. 서버 자체를 직접 확인한 것은 아닙니다. 대체 서버를 시작해도 되는 답은 이것뿐입니다.",
  "People looked and said this server is off or cut off. Nothing measured it, so this is not proof, and it runs out.":
    "사람이 직접 보고 이 서버가 꺼졌거나 끊겼다고 말한 것입니다. 측정한 것이 아니므로 증명이 아니며, 유효 기간이 지나면 사라집니다.",
  "Nothing was proved either way. A controller that took the request and did nothing looks exactly like this, so a person decides what happens next.":
    "어느 쪽도 증명되지 않았습니다. 요청만 받아들이고 아무것도 하지 않은 제어기도 똑같이 보이므로, 다음 조치는 사람이 결정합니다.",
  "Nothing was sent to the controller. The lines under what this did not prove say why, and what to do instead.":
    "제어기에 아무것도 보내지 않았습니다. 이유와 대신 할 일은 증명되지 않은 것 아래의 문장에 있습니다.",
  "No outcome is recorded": "기록된 결과가 없습니다",
  "The controller reports this server is on. That is what a failback wants, and what a fence must never end on.":
    "제어기가 이 서버는 켜져 있다고 보고합니다. 복귀에는 이것이 목표이지만, 차단이 이 상태로 끝나서는 안 됩니다.",
  "How to read these answers": "이 답을 읽는 방법",
  Answer: "답",
  "What it means": "의미",
  "Every answer carries a word and a marker of its own, so none of them depends on its colour.":
    "모든 답에는 고유한 낱말과 표식이 있으므로, 어느 것도 색에 의존하지 않습니다.",
  // One attempt, and what it proved.
  "Read the power state": "전원 상태 읽기",
  "Cut the power": "전원 차단",
  "Switch the server on": "서버 전원 켜기",
  "Switch it back on": "다시 켜기",
  "Switch it on": "전원 켜기",
  "Switch this server back on": "이 서버 다시 켜기",
  "Cut this server's power": "이 서버 전원 차단",
  "The power state now": "현재 전원 상태",
  "What has been asked of this controller": "이 제어기에 요청한 내역",
  "What this settled": "이 작업이 확정한 것",
  "What was asked": "요청한 작업",
  "Asked by": "요청자",
  "Part of the run": "소속 실행",
  "Why this was done": "사유",
  "Does this controller belong to this server?": "이 제어기는 이 서버의 것입니까?",
  "Proven to be this server's": "이 서버의 것으로 증명됨",
  "Not proven to be this server's": "이 서버의 것으로 증명되지 않음",
  "What this proved": "증명된 것",
  "What this did not prove": "증명되지 않은 것",
  "Nothing was proved": "증명된 것이 없습니다",
  "Nothing was left unproven": "증명되지 않은 것이 없습니다",
  "Which reading": "몇 번째 판독",
  "What the controller said": "제어기의 응답",
  "What went wrong": "실패 사유",
  "The power is off": "전원 꺼짐",
  "The power is on": "전원 켜짐",
  "The controller did not answer": "제어기가 응답하지 않았습니다",
  "The power state was never read": "전원 상태를 한 번도 읽지 못했습니다",
  "Nothing has been asked of this controller": "이 제어기에 요청한 내역이 없습니다",
  "WHY THIS SERVER'S POWER IS BEING CUT": "이 서버의 전원을 차단하는 사유",
  "WHY THIS SERVER IS BEING SWITCHED ON": "이 서버를 켜는 사유",
  "Say why this server's power is being cut": "이 서버의 전원을 차단하는 사유를 입력하세요",
  "Say why this server is being switched on": "이 서버를 켜는 사유를 입력하세요",
  "It goes on the record with who asked, when, and what was taken as proof.":
    "요청자·시각·무엇을 증거로 삼았는지와 함께 기록에 남습니다.",
  "This asks the controller to switch this server off hard, as if its power had been pulled. Anything the server was writing stops where it is. It cannot be taken back from here.":
    "전원을 뽑은 것처럼 서버를 강제로 끄도록 제어기에 요청합니다. 서버가 쓰고 있던 작업은 그 자리에서 멈춥니다. 여기서는 되돌릴 수 없습니다.",
  "Afterwards the power state is read twice and this server's own reports are checked. Only all of that together is a proven fence; anything less reads as not known.":
    "그다음 전원 상태를 두 번 읽고 이 서버 자신의 보고도 확인합니다. 그 전부가 맞아야 증명된 차단이며, 하나라도 빠지면 알 수 없음으로 표시됩니다.",
  "This asks the controller to switch this server on. It is a failback and never part of a fence: a server coming back while a replacement is running is how two of them write at once.":
    "이 서버를 켜도록 제어기에 요청합니다. 이것은 복귀이며 차단의 일부가 아닙니다. 대체 서버가 돌아가는 동안 원래 서버가 살아나면 두 서버가 동시에 쓰게 됩니다.",
  "A check reads the power state and changes nothing. One reading is never a fence: nothing asked for the power to be cut, nothing read the state a second time, and nothing checked that the server has stopped reporting.":
    "확인은 전원 상태를 읽을 뿐 아무것도 바꾸지 않습니다. 한 번의 판독은 결코 차단이 아닙니다. 전원 차단을 요청하지도, 상태를 두 번째로 읽지도, 서버가 보고를 멈췄는지 확인하지도 않았습니다.",
  "Every time this server's power was changed, or a change was refused, newest first, with the latest reading of the power state. A restart of KloudView does not lose them.":
    "이 서버의 전원이 바뀌었거나 변경이 거부된 기록이며, 최신 순입니다. 전원 상태는 가장 최근에 읽은 것 하나만 함께 남습니다. KloudView를 다시 시작해도 사라지지 않습니다.",
  // Two people's word.
  "Two people's word that this server is off": "이 서버가 꺼졌다는 두 사람의 확인",
  "Where this stands": "현재 상태",
  "Proven by this product?": "이 제품이 증명했습니까?",
  "No, and it never becomes proven": "아니요, 그리고 증명으로 바뀌지도 않습니다",
  "This is people's word and not proof. Nothing here measured whether this server can write, and the word runs out.":
    "이것은 사람의 확인이지 증명이 아닙니다. 이 서버가 쓰기를 할 수 있는지는 아무것도 측정하지 않았으며, 확인에는 유효 기간이 있습니다.",
  "People it takes": "필요한 인원",
  "One person's word counts for": "한 사람의 확인이 유효한 시간",
  "This pair runs out at": "두 사람의 확인이 만료되는 시각",
  "Not attested yet": "아직 확인되지 않음",
  "What the record says": "기록에 적힌 문장",
  "Who has given their word": "확인한 사람",
  "Nobody yet": "아직 없음",
  "Whose word has run out": "유효 기간이 지난 확인",
  "Who said it": "확인한 사람",
  "What they say": "확인 내용",
  "How they checked": "확인 방법",
  "What they checked": "실제로 확인한 것",
  "Runs out": "만료",
  "Nobody has looked at this server and said what they found":
    "이 서버를 직접 보고 확인한 사람이 아직 없습니다",
  "Say what you found": "확인 내용 기록",
  "Record what I found": "확인 내용 기록",
  "Its power is off": "전원이 꺼져 있음",
  "It can reach neither its storage nor its network": "스토리지에도 네트워크에도 닿지 못함",
  "At the rack, by looking at the server": "랙에서 서버를 직접 확인",
  "At the power strip": "전원 분배 장치에서 확인",
  "At the switch port": "스위치 포트에서 확인",
  "At the storage fabric": "스토리지 패브릭에서 확인",
  "At the controller's own console": "제어기 자체 콘솔에서 확인",
  "WHAT YOU FOUND": "확인한 내용",
  "HOW YOU CHECKED IT": "확인 방법",
  "WHAT YOU ACTUALLY CHECKED": "실제로 확인한 것",
  "Which outlet, which port, which reading": "어느 콘센트, 어느 포트, 어떤 표시였는지",
  "Either means this server cannot write. The record keeps which of the two you checked.":
    "둘 다 이 서버가 쓰기를 할 수 없다는 뜻입니다. 둘 중 어느 쪽을 확인했는지는 기록에 남습니다.",
  "The whole value of this record is that somebody can weigh it afterwards, so it is required and it is kept.":
    "이 기록의 가치는 나중에 누군가 판단할 수 있다는 데 있으므로, 반드시 입력해야 하며 그대로 보관됩니다.",
  "Say what you checked": "확인한 내용을 입력하세요",
  "Which outlet, which port, which reading. The whole value of this record is that somebody can weigh it afterwards.":
    "어느 콘센트, 어느 포트, 어떤 표시였는지. 이 기록의 가치는 나중에 누군가 판단할 수 있다는 데 있습니다.",
  // Who may declare a disaster.
  "Who may declare": "선언 권한자",
  "Who may declare a disaster": "재해를 선언할 수 있는 사람",
  "Standing now": "현재 자격",
  "Who the team could field": "팀에서 나설 수 있는 사람",
  "Could declare now": "지금 선언 가능",
  "Could not declare now": "지금 선언 불가",
  Person: "사람",
  Team: "팀",
  "Nobody may declare a disaster for this group": "이 그룹의 재해를 선언할 수 있는 사람이 없습니다",
  "Nobody on this list could declare a disaster today":
    "이 목록에 있는 누구도 오늘 재해를 선언할 수 없습니다",
  "A list nobody on it can act on is the same as no list at all. Put somebody on it who is still working here.":
    "아무도 실행할 수 없는 목록은 목록이 없는 것과 같습니다. 아직 재직 중인 사람을 넣으세요.",
  "The grant a change to this list needs": "이 목록을 바꾸는 데 필요한 권한",
  "It is separate from editing the group, because somebody who may correct a description is not thereby somebody who may decide which server gets switched off.":
    "그룹 수정 권한과는 별개입니다. 설명을 고칠 수 있는 사람이 곧 어느 서버를 끌지 정할 수 있는 사람은 아니기 때문입니다.",
  'Nobody can add themselves to this list, through a team or any other way. Ask somebody else who holds the grant below to add you, so that "add yourself and declare alone" has no first step.':
    '팀을 통해서든 다른 방법으로든 누구도 자기 자신을 이 목록에 넣을 수 없습니다. 아래 권한을 가진 다른 사람에게 요청하세요. "스스로 넣고 혼자 선언한다"는 첫걸음부터 막혀 있습니다.',
  // Toasts these screens raise.
  "Nothing to record": "등록할 것이 없습니다",
  "Every server this console can see already has a management controller recorded.":
    "이 콘솔에서 보이는 모든 서버에 이미 관리 제어기가 등록되어 있습니다.",
  "Say why this server's power is being changed": "이 서버의 전원을 바꾸는 사유를 입력하세요",
  "It goes on the record with who asked and what was taken as proof. Say why before cutting the power.":
    "요청자와 무엇을 증거로 삼았는지와 함께 기록에 남습니다. 전원을 차단하기 전에 사유를 입력하세요.",
  "A failback is a decision somebody makes on purpose. Say why before switching the server on.":
    "복귀는 누군가 의도적으로 내리는 결정입니다. 서버를 켜기 전에 사유를 입력하세요.",

  // ---- Where a protection group's traffic goes: the one request and the one
  // DNS update written down beforehand, and what the world outside this server
  // says the names answer with now. ----
  //
  // The three answers keep their own brackets in Korean too: the bracket shape
  // is one of the four signals that tell them apart, and a reader who sees no
  // colour reads the same difference in either language.
  "Where this group's traffic goes": "이 그룹의 트래픽이 가는 곳",
  "Write down where this group's traffic goes": "이 그룹의 트래픽이 갈 곳 작성",
  "Edit where this group's traffic goes": "이 그룹의 트래픽이 갈 곳 수정",
  "Delete where this group's traffic goes": "이 그룹의 트래픽 전환 삭제",
  "Move this group's traffic now": "지금 이 그룹의 트래픽 이동",
  "What these names answer now": "지금 이 이름들의 응답",
  "Move the traffic now": "지금 트래픽 이동",
  "Move the traffic": "트래픽 이동",
  "Look from outside": "바깥에서 확인",
  "Edit what is written down": "작성된 내용 수정",
  "Delete it": "삭제",
  "Write one down": "작성하기",
  "Save it": "저장",
  // The three answers, each with its own word and its own brackets.
  "Traffic moved": "트래픽 이동함",
  "Traffic did not move": "트래픽 이동 안 함",
  "[TRAFFIC MOVED]": "[트래픽 이동함]",
  "{TRAFFIC DID NOT MOVE}": "{트래픽 이동 안 함}",
  "Every name was resolved at every resolver that was declared, and every one answered the address that was asked for. This is the only answer that says traffic is at the replacement.":
    "지정한 모든 리졸버에서 모든 이름을 조회했고, 전부 요청한 주소로 응답했습니다. 트래픽이 대체 서버에 도달했다고 말하는 답은 이것뿐입니다.",
  "The resolvers answered, and what they answered is not what was asked for. The DNS server accepting the update does not soften this.":
    "리졸버들이 응답했고, 그 응답은 요청한 것이 아닙니다. DNS 서버가 업데이트를 받아들였다는 사실은 이 결론을 누그러뜨리지 않습니다.",
  "Nothing was settled. A request that was accepted and changed nothing looks exactly like this, so a person decides what happens next and looks again from outside.":
    "아무것도 확정되지 않았습니다. 받아들여졌지만 아무것도 바꾸지 않은 요청도 똑같이 보이므로, 다음 조치는 사람이 결정하고 바깥에서 다시 확인합니다.",
  "An accepted request is never traffic that moved. A server that answers NOERROR and goes on serving the old address has accepted and changed nothing, so what the call answered is context here and never the verdict.":
    "요청이 받아들여진 것은 결코 트래픽이 이동한 것이 아닙니다. NOERROR로 응답하고도 계속 이전 주소를 돌려주는 서버는 받아들이기만 하고 아무것도 바꾸지 않은 것이므로, 호출이 돌려준 답은 여기서 참고 정보일 뿐 판정이 아닙니다.",
  "This update is never sent a second time. The first one may already have changed the zone, so what settles it is looking from outside, which sends nothing.":
    "이 업데이트는 두 번 보내지 않습니다. 처음 것이 이미 존을 바꿨을 수 있으므로, 결론을 내리는 방법은 아무것도 보내지 않는 바깥에서의 확인입니다.",
  "The only honest answer to how long clients keep the old address is the TTL the record carried before the update. The new TTL says nothing about the answers already in caches.":
    "클라이언트가 이전 주소를 얼마나 오래 유지하는지에 대한 정직한 답은, 업데이트 전에 그 레코드가 갖고 있던 TTL뿐입니다. 새 TTL은 이미 캐시에 들어간 응답에 대해 아무것도 말해 주지 않습니다.",
  // What was written down.
  "The request this switch sends": "이 전환이 보내는 요청",
  "The names this switch moves": "이 전환이 옮기는 이름",
  "The files this switch names": "이 전환이 참조하는 파일",
  "What has been asked of this switch": "이 전환에 요청한 내역",
  "Nothing is written down for this group": "이 그룹에 작성된 내용이 없습니다",
  "This group has no traffic switch written down": "이 그룹에는 작성된 트래픽 전환이 없습니다",
  "On the day its primary fails, moving its traffic is something somebody types from memory. Write down the one request and the one update now, while there is time to review them.":
    "주 사이트가 멈추는 날, 트래픽 이동은 누군가 기억에 의존해 직접 입력하는 일이 됩니다. 검토할 시간이 있는 지금 요청 하나와 업데이트 하나를 작성해 두세요.",
  "This switch has never been carried out or looked at": "이 전환은 실행되거나 확인된 적이 없습니다",
  "This switch names no files": "이 전환이 참조하는 파일이 없습니다",
  "This request carries no headers of its own": "이 요청에는 자체 헤더가 없습니다",
  "This switch moves no names": "이 전환이 옮기는 이름이 없습니다",
  "This request sends no body.": "이 요청은 본문을 보내지 않습니다.",
  "No resolver is declared, so nothing could settle this switch":
    "지정된 리졸버가 없으므로 이 전환의 결과를 확정할 방법이 없습니다",
  "This switch moves no names, so nothing outside this server could settle it":
    "이 전환이 옮기는 이름이 없으므로, 이 서버 바깥에서 결과를 확정할 수 있는 것이 없습니다",
  "No resolver was asked, so nothing was settled": "어떤 리졸버에도 묻지 않았으므로 아무것도 확정되지 않았습니다",
  "A resolver a customer's clients actually use, never the server the update was sent to: a server answering its own update agrees with itself and proves nothing.":
    "고객의 클라이언트가 실제로 쓰는 리졸버여야 하며, 업데이트를 보낸 서버는 안 됩니다. 자기 업데이트에 스스로 응답하는 서버는 자기 자신과 일치할 뿐 아무것도 증명하지 못합니다.",
  "Written down": "작성 시각",
  "Written down by": "작성자",
  "Why this is the right move": "이것이 옳은 조치인 이유",
  "How it is sent": "전송 방식",
  "Where it is sent": "전송 대상",
  "How the certificate is checked": "인증서 검증 방식",
  "How long it is given": "허용 시간",
  "The server the update is sent to": "업데이트를 보낼 서버",
  "TSIG key file": "TSIG 키 파일",
  "The body it sends": "보내는 본문",
  "Where the result is checked from": "결과를 확인할 곳",
  "POST, which changes something at the far end": "POST(상대편의 무언가를 바꿈)",
  "PUT, which changes something at the far end": "PUT(상대편의 무언가를 바꿈)",
  "Checked against this host's own authorities": "이 호스트의 인증기관으로 검증",
  "A, an IPv4 address": "A(IPv4 주소)",
  "AAAA, an IPv6 address": "AAAA(IPv6 주소)",
  Header: "헤더",
  "File its value comes from": "값이 담긴 파일",
  "Field in that file": "그 파일의 필드",
  "What it must answer with": "응답해야 할 값",
  "TTL after the update": "업데이트 후 TTL",
  File: "파일",
  "Can this server read it?": "이 서버가 읽을 수 있습니까?",
  "These are file names in the credential directory on the KloudView server's own host. The TSIG key and every header value are read there when the switch is sent, and never pass through this screen, this console, or the server's answers.":
    "KloudView 서버 호스트의 자격 증명 디렉터리에 있는 파일 이름입니다. TSIG 키와 모든 헤더 값은 전환을 보낼 때 거기서 읽으며, 이 화면에도, 이 콘솔에도, 서버의 응답에도 절대 실리지 않습니다.",
  // One attempt.
  Attempt: "시도",
  "How it was settled": "확정 방법",
  "It never heard an answer": "응답을 받지 못했습니다",
  "By resolving the names from outside this server": "이 서버 바깥에서 이름을 조회해서",
  "By the call that started it answering": "시작한 호출이 응답해서",
  "What this attempt says in one sentence": "이 시도를 한 문장으로",
  "How long clients may keep the old address": "클라이언트가 이전 주소를 유지할 수 있는 시간",
  "No name was updated, so no old TTL was read": "업데이트된 이름이 없어 이전 TTL을 읽지 않았습니다",
  "The request that was sent": "보낸 요청",
  "The update that was sent": "보낸 업데이트",
  "What the far end answered": "상대편의 응답",
  "It accepted the request, which settles nothing": "요청을 받아들였을 뿐, 아무것도 확정하지 않습니다",
  "It refused the request": "요청을 거부했습니다",
  "It was sent and never answered, so the far end may have acted on it":
    "보냈지만 응답이 없었습니다. 상대 쪽이 이미 실행했을 수 있습니다",
  "Do not send this switch again. The far end may already have carried it out, and sending it twice is how traffic ends up in two places. Have somebody read the far end's own record, then settle this attempt by looking from outside.":
    "이 전환을 다시 보내지 마세요. 상대 쪽이 이미 실행했을 수 있고, 두 번 보내면 트래픽이 두 곳으로 갈라집니다. 상대 쪽 기록을 사람이 직접 확인한 뒤, 바깥에서 조회해 이 시도를 매듭지으세요.",
  "Where it was sent": "전송 대상",
  "The status it answered with": "응답 상태 코드",
  "The server it was sent to": "전송한 서버",
  "What the server answered": "서버의 응답",
  "What each name answers, from outside this server": "이 서버 바깥에서 본 각 이름의 응답",
  "What this name settled": "이 이름이 확정한 것",
  "What was asked for": "요청한 값",
  "The old record's TTL": "이전 레코드의 TTL",
  "Where that number came from": "그 숫자의 출처",
  "The server that holds the zone, so it is the longest a client may hold it":
    "존을 보유한 서버이므로, 클라이언트가 유지할 수 있는 최장 시간입니다",
  "A resolver's own cache, so it is a lower bound and the real one may be longer":
    "리졸버 자신의 캐시이므로 하한값이며, 실제 시간은 더 길 수 있습니다",
  "Nowhere: this name did not resolve before the update":
    "없음: 이 이름은 업데이트 전에 조회되지 않았습니다",
  "What it answered before": "이전 응답 값",
  "Nothing: it did not resolve": "없음: 조회되지 않았습니다",
  "What this name answers now": "이 이름의 현재 응답",
  Resolver: "리졸버",
  "What it settles": "확정하는 것",
  "What it answered": "응답 값",
  "In the server's words": "서버가 쓴 문장",
  "It answers what was asked for": "요청한 값으로 응답합니다",
  "It answers something else": "다른 값으로 응답합니다",
  "This resolver could not be believed": "이 리졸버의 응답은 신뢰할 수 없습니다",
  "A switch was started and never heard an answer": "전환이 시작되었으나 응답을 받지 못했습니다",
  "Looking sends nothing. It resolves the names at the resolvers this switch declares and says what they answer, which is what settles an attempt whose answer was lost.":
    "확인은 아무것도 보내지 않습니다. 이 전환이 지정한 리졸버에서 이름을 조회해 응답을 알려 줄 뿐이며, 응답을 잃어버린 시도는 이렇게 확정합니다.",
  // The form.
  "HOW IT IS SENT": "전송 방식",
  "WHERE IT IS SENT": "전송 대상",
  "HEADERS IT CARRIES": "함께 보내는 헤더",
  "THE BODY IT SENDS": "보내는 본문",
  "HOW LONG THE REQUEST IS GIVEN": "요청 허용 시간",
  "THE SERVER THE UPDATE IS SENT TO": "업데이트를 보낼 서버",
  ZONE: "존",
  "TSIG KEY FILE": "TSIG 키 파일",
  "THE NAMES AND WHAT THEY MUST ANSWER WITH": "이름과 응답해야 할 값",
  "WHERE THE RESULT IS CHECKED FROM": "결과를 확인할 곳",
  "HOW LONG EACH LOOK IS GIVEN": "확인 1회 허용 시간",
  "WHY THIS IS THE RIGHT MOVE": "이것이 옳은 조치인 이유",
  "A switch changes something at the far end, so it is a POST or a PUT and never a GET. Leave it empty for a group whose traffic moves by name alone.":
    "전환은 상대편의 무언가를 바꾸므로 POST나 PUT이며 GET은 아닙니다. 이름만으로 트래픽을 옮기는 그룹이라면 비워 두세요.",
  "An http or https URL with a host. A URL carrying a user name or a password is refused: name a header and the file its value comes from instead.":
    "호스트가 있는 http 또는 https URL입니다. 사용자 이름이나 비밀번호가 담긴 URL은 거부됩니다. 대신 헤더와 그 값이 담긴 파일을 지정하세요.",
  "An https endpoint's certificate is checked one of these three ways. There is no fourth way and nothing on this screen turns the check off; a plain http URL carries none of them, because there is no certificate to check.":
    "https 엔드포인트의 인증서는 이 세 가지 방식 중 하나로 검증합니다. 네 번째 방식은 없으며 이 화면의 어떤 항목도 검증을 끄지 않습니다. 평문 http URL은 검증할 인증서가 없으므로 어느 방식도 쓰지 않습니다.",
  "The name of the authority's certificate in the credential directory, for an endpoint checked against a named authority.":
    "지정한 인증기관으로 검증하는 엔드포인트를 위해, 자격 증명 디렉터리에 있는 인증기관 인증서의 파일 이름입니다.",
  "The digest of the one certificate accepted. A digest is public: it is not a secret and nothing here asks for one.":
    "허용할 인증서 하나의 해시값입니다. 해시값은 공개 정보이며 비밀이 아닙니다. 이 화면은 비밀을 묻지 않습니다.",
  "Only where the name on the certificate is not the host in the URL above.":
    "인증서에 적힌 이름이 위 URL의 호스트와 다를 때만 입력합니다.",
  "One header a line, as the header name, then the file in the credential directory, then the field in that file. The value itself is never typed here and never stored.":
    "한 줄에 헤더 하나씩, 헤더 이름, 자격 증명 디렉터리의 파일, 그 파일의 필드 순으로 적습니다. 값 자체는 여기에 입력하지도, 저장하지도 않습니다.",
  "Plain text, with {{name}} where a value is filled in. It is checked against a sample when the switch is saved, so a typo is found now rather than on the day.":
    "값이 채워질 자리에 {{이름}}을 쓴 평문입니다. 전환을 저장할 때 예시로 검사하므로, 오타는 당일이 아니라 지금 발견됩니다.",
  "Seconds, 1 to 60. A load balancer answers in under a minute or it is not answering.":
    "1~60초입니다. 로드 밸런서는 1분 안에 응답하거나, 응답하지 않는 것입니다.",
  "A host or host:port. Leave it empty for a group whose traffic moves by a request alone.":
    "호스트 또는 호스트:포트입니다. 요청만으로 트래픽을 옮기는 그룹이라면 비워 두세요.",
  "A server that holds one zone refuses an update about another, so every name below has to be in this one.":
    "한 존을 보유한 서버는 다른 존에 대한 업데이트를 거부하므로, 아래 모든 이름은 이 존에 속해야 합니다.",
  "The name of the file in the credential directory holding the algorithm, the key name and the secret. An unsigned update is one anybody on the path could have sent.":
    "알고리즘·키 이름·비밀이 담긴 자격 증명 디렉터리 파일의 이름입니다. 서명 없는 업데이트는 경로상의 누구든 보낼 수 있었던 업데이트입니다.",
  "One name a line, as the name, then A or AAAA, then the address it must answer with after the switch, then the TTL in seconds.":
    "한 줄에 이름 하나씩, 이름, A 또는 AAAA, 전환 후 응답해야 할 주소, TTL(초) 순으로 적습니다.",
  "One resolver a line, at least one. A resolver a customer's clients actually use, never the server the update was sent to: that one agrees with itself and proves nothing.":
    "한 줄에 리졸버 하나씩, 최소 하나는 필요합니다. 고객의 클라이언트가 실제로 쓰는 리졸버여야 하며, 업데이트를 보낸 서버는 안 됩니다. 그 서버는 자기 자신과 일치할 뿐 아무것도 증명하지 못합니다.",
  "Seconds, 1 to 60.": "1~60초입니다.",
  "For whoever reads this on the day, who will not be whoever wrote it.":
    "당일에 이 글을 읽을 사람을 위한 것이며, 그 사람은 작성자가 아닙니다.",
  "The request it sends": "보내는 요청",
  "This moves this group's traffic to the addresses written down below. Clients that already resolved the old address keep using it until their copy runs out, which is read and reported afterwards.":
    "이 그룹의 트래픽을 아래에 적힌 주소로 옮깁니다. 이전 주소를 이미 조회한 클라이언트는 자기 사본이 만료될 때까지 그 주소를 계속 씁니다. 그 시간은 이후에 읽어서 알려 드립니다.",
  "This removes what is written down about where this group's traffic goes. Nothing is sent anywhere and no name changes: what goes is the plan, so on the day its primary fails there is nothing here to carry out.":
    "이 그룹의 트래픽이 갈 곳에 대해 작성된 내용을 삭제합니다. 아무 데도 전송하지 않고 어떤 이름도 바뀌지 않습니다. 사라지는 것은 계획이며, 주 사이트가 멈추는 날 여기서 실행할 것이 없어집니다.",

  // ---- How a protection group's services can be proved to answer: a person
  // writing down the question, and this server going and asking it from
  // outside the node. ----
  "How these services can be proved to answer": "이 서비스들이 응답함을 증명하는 방법",
  "Write down how this service answers": "이 서비스의 응답 확인 방법 작성",
  "Edit this check": "이 점검 수정",
  "Delete this check": "이 점검 삭제",
  "What this check reads right now": "이 점검의 현재 판독 결과",
  "Write it down": "작성",
  "Check it now": "지금 점검",
  "+ Add a check": "+ 점검 추가",
  "A check is this server asking the service, over the network, from outside its node":
    "점검은 이 서버가 네트워크를 통해, 노드 바깥에서 서비스에 직접 물어보는 것입니다",
  "It is not a socket an agent reported. An agent reporting at all means the node it runs on is the node that was supposed to be dead.":
    "에이전트가 보고한 소켓이 아닙니다. 에이전트가 보고를 하고 있다는 것 자체가, 그 에이전트가 도는 노드는 죽었어야 할 바로 그 노드라는 뜻입니다.",
  // The three answers, each with its own word and its own brackets.
  "It answered": "응답함",
  "Not what was asked for": "기대와 다름",
  "Nothing was concluded": "확인 불가",
  "[IT ANSWERED]": "[응답함]",
  "{NOT AS EXPECTED}": "{기대와 다름}",
  "<NOTHING CONCLUDED>": "<확인 불가>",
  "Something answered this server at this address, at this moment, and it answered what the declaration asked for. It does not say the service is well; what it leaves open is listed beside it every time.":
    "이 시각 이 주소에서 무언가가 이 서버에 응답했고, 그 응답은 선언에서 요구한 것이었습니다. 서비스가 정상이라는 뜻은 아닙니다. 확인되지 않은 것은 언제나 바로 옆에 함께 적힙니다.",
  "An answer came back and it is not the one asked for: the wrong status, the text missing, a database in recovery or read-only, or a connection refused outright by a host that is up.":
    "응답이 돌아왔지만 요구한 것이 아닙니다. 상태 코드가 다르거나, 문자열이 없거나, 데이터베이스가 복구 중이거나 읽기 전용이거나, 살아 있는 호스트가 연결을 명확히 거부한 경우입니다.",
  "Nothing was concluded. A timeout, a certificate that is not the expected one, a credential that would not resolve, or a check that did not run all look exactly like this, and none of them is a pass.":
    "아무것도 결론 내리지 못했습니다. 시간 초과, 기대와 다른 인증서, 읽지 못한 자격 증명, 아예 실행되지 않은 점검이 모두 똑같이 보이며, 그중 어느 것도 통과가 아닙니다.",
  // What a declaration says before any reading is taken.
  "This server asks this question": "이 서버가 이 질문을 합니다",
  "Declared and never checked": "점검 안 함",
  "Switched off, so it is not asked": "꺼 둠: 묻지 않습니다",
  "[ASKED]": "[점검함]",
  "(NEVER CHECKED)": "(점검 안 함)",
  "/SWITCHED OFF/": "/꺼 둠/",
  "MySQL is declared here and never checked. The kind is kept so that an operator who writes down how their MySQL would be proved puts the gap on a screen, rather than the service looking as though nobody thought about it. A procedure that reads this as a service being back is reading a check that did not run.":
    "MySQL은 여기에 선언만 할 뿐 점검하지 않습니다. 이 종류를 남겨 둔 것은, MySQL을 어떻게 증명할지 적어 둔 운영자의 빈틈이 화면에 드러나게 하려는 것입니다. 그래야 그 서비스가 아무도 생각하지 않은 것처럼 보이지 않습니다. 이것을 서비스가 복구된 것으로 읽는 절차는 실행되지 않은 점검을 읽고 있는 것입니다.",
  "A check kept but not asked. A gap an operator has recorded is better on a screen than deleted, and a reading of a switched-off check concludes nothing and is never a pass.":
    "남겨 두되 묻지 않는 점검입니다. 운영자가 기록해 둔 빈틈은 지우는 것보다 화면에 두는 편이 낫고, 꺼 둔 점검의 판독은 아무것도 결론 내리지 않으며 결코 통과가 아닙니다.",
  // What kind of question a check asks.
  "PostgreSQL, asked whether it would take a write": "PostgreSQL(쓰기를 받을지 물어봄)",
  "MySQL or MariaDB, declared and never asked": "MySQL 또는 MariaDB(선언만 하고 묻지 않음)",
  "HTTP, asked for a page": "HTTP(페이지를 요청함)",
  "TCP, a connection and nothing else": "TCP(연결만 하고 그 외에는 아무것도 하지 않음)",
  "This server connects, authenticates, and reads whether the session it was given is in recovery or read-only. It never writes.":
    "이 서버가 접속하고 인증한 뒤, 받은 세션이 복구 중인지 읽기 전용인지 확인합니다. 쓰기는 절대 하지 않습니다.",
  "This server has no MySQL client, so a check of this kind is stored and never asked. Every reading of it concludes nothing and says so.":
    "이 서버에는 MySQL 클라이언트가 없으므로, 이 종류의 점검은 저장만 하고 묻지 않습니다. 모든 판독이 아무것도 결론 내리지 않으며 그렇다고 말합니다.",
  "This server asks for one page and reads the status, and the body only where a string to look for was written down.":
    "이 서버가 페이지 하나를 요청해 상태 코드를 읽고, 찾을 문자열이 적혀 있을 때만 본문을 읽습니다.",
  "This server opens a connection and reads nothing but whether it stayed open. It is the weakest check there is.":
    "이 서버가 연결을 열고, 그 연결이 유지되었는지 외에는 아무것도 읽지 않습니다. 가장 약한 점검입니다.",
  // One check as the table holds it.
  "Is it asked?": "묻습니까?",
  "What it asks": "묻는 내용",
  "Where this server dials": "이 서버가 접속하는 곳",
  "What it asks for": "요청 내용",
  "Statuses it accepts": "기대 상태 코드",
  "Text the body must hold": "본문 포함 문자열",
  "Nothing, so the body is not fetched at all": "없음: 본문을 아예 가져오지 않습니다",
  "No TLS, so nothing authenticated who answered": "TLS 없음: 누가 응답했는지 아무것도 인증하지 않았습니다",
  "Nothing says how this service can be proved to answer":
    "이 서비스가 응답함을 증명하는 방법이 적혀 있지 않습니다",
  "The only answer this product has for it is the node's own agent reporting a listening socket, and a socket being open is not a service answering.":
    "이 제품이 가진 답은 노드 자신의 에이전트가 보고한 열린 소켓뿐이며, 소켓이 열려 있다는 것은 서비스가 응답한다는 뜻이 아닙니다.",
  "This group protects no services, so there is nothing to prove":
    "이 그룹이 보호하는 서비스가 없으므로 증명할 것이 없습니다",
  "These are file names in the credential directory on the KloudView server's own host. The user name and, where a database asks for one, the password are read there when the check runs, and never pass through this screen, this console, or the server's answers.":
    "KloudView 서버 호스트의 자격 증명 디렉터리에 있는 파일 이름입니다. 사용자 이름과, 데이터베이스가 요구하는 경우의 비밀번호는 점검을 실행할 때 거기서 읽으며, 이 화면에도, 이 콘솔에도, 서버의 응답에도 절대 실리지 않습니다.",
  // One reading.
  "What this reading settled": "이 판독이 확정한 것",
  // A check proves far less than a fence, so its two lists do not borrow the
  // fence's word for it: what was confirmed, and what was not.
  "What this reading proved": "확인된 것",
  "What this reading did not prove": "확인되지 않은 것",
  "What was dialled": "실제로 접속한 곳",
  "What this reading says in one sentence": "이 판독을 한 문장으로",
  "What came back": "돌아온 값",
  "The server sent no list of what this reading leaves open":
    "서버가 이 판독에서 확인되지 않은 것의 목록을 보내지 않았습니다",
  "No check this server can make says a service is well. What a reading leaves open is therefore never empty and never behind a disclosure: it is the half of the answer a person deciding whether to start a replacement server has to read.":
    "이 서버가 할 수 있는 어떤 점검도 서비스가 정상이라고 말하지 않습니다. 그래서 판독에서 확인되지 않은 것은 결코 비어 있지 않고 접어 두지도 않습니다. 대체 서버를 띄울지 결정하는 사람이 반드시 읽어야 할 나머지 절반이기 때문입니다.",
  // The form.
  "WHAT THIS CHECK IS CALLED": "이 점검의 이름",
  "WHERE THIS SERVER DIALS": "이 서버가 접속하는 곳",
  PORT: "포트",
  "HOW LONG ONE READING IS GIVEN": "판독 1회 허용 시간",
  "WHAT IT ASKS FOR": "요청 내용",
  "STATUSES IT ACCEPTS": "기대 상태 코드",
  "TEXT THE BODY MUST HOLD": "본문 포함 문자열",
  "CLIENT CERTIFICATE FILE": "클라이언트 인증서 파일",
  "IS IT ASKED?": "묻습니까?",
  "WHY THIS IS THE RIGHT QUESTION": "이것이 옳은 질문인 이유",
  "A check belongs to the service on the node, not to the group. How to prove this database answers does not stop being true because somebody reorganised which group that node fails over with.":
    "점검은 그룹이 아니라 노드 위의 서비스에 속합니다. 이 데이터베이스가 응답함을 증명하는 방법은, 누군가 그 노드가 어느 그룹과 함께 넘어가는지를 바꿨다고 해서 거짓이 되지 않습니다.",
  "One service can carry up to four checks, so each needs a name somebody can act on at three in the morning.":
    "서비스 하나는 최대 네 개의 점검을 가질 수 있으므로, 각 점검에는 새벽 세 시에도 알아보고 조치할 수 있는 이름이 필요합니다.",
  "Written down separately from anything an agent reported, because the whole point is to reach the service without asking the node. A name nothing answers for yet is kept: on a disaster day the name is one of the things that moves.":
    "에이전트가 보고한 것과는 별개로 적습니다. 노드에 묻지 않고 서비스에 닿는 것이 핵심이기 때문입니다. 아직 아무도 응답하지 않는 이름도 그대로 남깁니다. 재해 당일에는 이름 자체가 옮겨 가는 것 중 하나이기 때문입니다.",
  "Seconds, 1 to 30, or empty for 5. A check that has not answered in half a minute has told the operator what they need to know.":
    "1~30초이며, 비워 두면 5초입니다. 30초 안에 응답하지 않은 점검은 이미 운영자에게 필요한 것을 알려 준 셈입니다.",
  "A check is a read, so it asks with GET or HEAD and nothing else. This server does not POST into a service to find out whether it is up.":
    "점검은 읽기이므로 GET 또는 HEAD로만 묻습니다. 이 서버는 서비스가 살아 있는지 알아보려고 POST를 보내지 않습니다.",
  "Up to eight codes, separated by commas, or empty for 200.":
    "쉼표로 구분해 최대 여덟 개이며, 비워 두면 200입니다.",
  "Without it the body is not fetched at all, which is what makes a check against a load balancer's canned 200 worth so much less. A HEAD asks for no body, so it cannot be checked for text.":
    "이 값이 없으면 본문을 아예 가져오지 않습니다. 로드 밸런서가 기계적으로 돌려주는 200만 보는 점검의 가치가 훨씬 떨어지는 이유입니다. HEAD는 본문을 요청하지 않으므로 문자열을 검사할 수 없습니다.",
  "PostgreSQL needs one, because there is no connection without one. MySQL takes none: it connects to the server and reads the server's own settings.":
    "PostgreSQL은 데이터베이스 없이는 접속 자체가 없으므로 반드시 필요합니다. MySQL은 받지 않습니다. 서버에 접속해 서버 자신의 설정을 읽습니다.",
  "The role a database check connects as needs nothing beyond the right to connect: every reading it takes is a server setting, not a table. Prefer a credential with no password at all and let the database decide by its own host-based rules, or name a client certificate.":
    "데이터베이스 점검이 접속할 때 쓰는 역할에는 접속 권한 외에 아무것도 필요하지 않습니다. 읽는 값은 모두 테이블이 아니라 서버 설정이기 때문입니다. 비밀번호가 아예 없는 자격 증명을 쓰고 데이터베이스의 호스트 기반 규칙이 판단하게 하거나, 클라이언트 인증서를 지정하는 쪽이 좋습니다.",
  "A file holding the certificate and its private key this server presents. With it, and a credential with no password, nothing that can reach the database is a secret this server could leak in an answer.":
    "이 서버가 제시할 인증서와 그 개인 키가 담긴 파일입니다. 이것을 쓰고 자격 증명에 비밀번호가 없으면, 데이터베이스에 닿을 수 있는 것 중 이 서버가 응답으로 흘릴 수 있는 비밀은 하나도 없습니다.",
  "A service reached over TLS has its certificate checked one of these three ways. There is no fourth way and nothing on this screen turns the check off. A check with no mode reaches the service over plain HTTP, which is allowed because a bank's internal service often answers that way, and every reading taken that way says in so many words that nothing authenticated who answered.":
    "TLS로 닿는 서비스의 인증서는 이 세 가지 방식 중 하나로 검증합니다. 네 번째 방식은 없으며 이 화면의 어떤 항목도 검증을 끄지 않습니다. 방식을 고르지 않은 점검은 평문 HTTP로 서비스에 닿습니다. 은행 내부 서비스가 그렇게 응답하는 경우가 많아 허용하며, 그렇게 얻은 판독은 누가 응답했는지 아무것도 인증하지 않았다고 분명히 적습니다.",
  "The name of the authority's certificate in the credential directory, for a service checked against a named authority.":
    "지정한 인증기관으로 검증하는 서비스를 위해, 자격 증명 디렉터리에 있는 인증기관 인증서의 파일 이름입니다.",
  "Only where the name on the certificate is not the address above, which is the normal case for a service reached by address.":
    "인증서에 적힌 이름이 위 주소와 다를 때만 입력합니다. 주소로 접속하는 서비스에서는 보통 그렇습니다.",
  "For whoever reads it on the day, who will not be whoever wrote it.":
    "당일에 이것을 읽을 사람을 위한 것이며, 그 사람은 작성자가 아닙니다.",
  "A check nobody can run right now is better switched off than deleted, so the gap stays on the screen.":
    "지금 실행할 수 없는 점검은 지우기보다 꺼 두는 편이 낫습니다. 그래야 빈틈이 화면에 남습니다.",
  "This removes one way of proving this service answers. Nothing is sent to the service and nothing about it changes; what goes is the question, so on the day its node fails there is one less thing to ask.":
    "이 서비스가 응답함을 증명하는 방법 하나를 삭제합니다. 서비스에는 아무것도 보내지 않고 서비스 자체는 달라지지 않습니다. 사라지는 것은 질문이며, 그 노드가 멈추는 날 물어볼 것이 하나 줄어듭니다.",

  // ---- a disaster failover ----
  // The three answers, each with its own word. 증명됨 and 사람이 확인함 are the
  // words the fencing screens already use, so a reader who learnt them there
  // reads them the same way here. 알 수 없음 is neither of the other two.
  Proven: "증명됨",
  "Attested, not proven": "사람이 확인함, 증명 아님",
  "[PROVEN]": "[증명됨]",
  "Something measured this and it holds.": "무언가가 이것을 측정했고 그 결과가 유지됩니다.",
  "The management controller reported the power off twice and the server went quiet. Nothing read the server itself. It settles a fence, and a controller can be wrong.":
    "관리 제어기가 전원이 꺼졌다고 두 번 보고했고 서버의 보고도 멈췄습니다. 서버 자체를 직접 확인한 것은 아닙니다. 차단은 이것으로 정리되지만, 제어기의 보고가 틀릴 수 있습니다.",
  "People looked and said so, under their own accounts. Nothing measured it, so it is not proof, and it runs out.":
    "사람이 직접 보고 자기 계정으로 그렇게 말한 것입니다. 측정한 것이 아니므로 증명이 아니며, 유효 기간이 지나면 사라집니다.",
  "Nothing was established either way. A step that was sent and never answered looks exactly like one that was never sent, so this never means it is fine and never means it is down. A person decides what happens next.":
    "어느 쪽도 확인되지 않았습니다. 보냈으나 응답이 없는 단계는 아예 보내지 않은 단계와 똑같이 보이므로, 이것은 정상이라는 뜻도 아니고 중단되었다는 뜻도 아닙니다. 다음 조치는 사람이 결정합니다.",
  "Four answers and they stay four. Each carries a word and a marker of its own, so none of them depends on its colour.":
    "답은 넷이며 넷으로 유지됩니다. 각각 고유한 낱말과 표식이 있으므로, 어느 것도 색에 의존하지 않습니다.",

  // A drill, or the real thing. The words DRILL and REAL themselves are the
  // server's and are never translated: they are marked data-i18n-skip so that
  // the one word a reader checks is the same word on every screen, in every
  // message and on every record, in either language.
  "This is an exercise. It runs the whole procedure against real hosts, and every record it writes says DRILL.":
    "이것은 훈련입니다. 실제 호스트를 대상으로 절차 전체를 수행하며, 여기서 남기는 모든 기록에 DRILL이 적힙니다.",
  "This is not an exercise. Services are being moved and data will be lost.":
    "이것은 훈련이 아닙니다. 서비스가 실제로 옮겨지며 데이터가 유실됩니다.",
  "This declaration did not say whether it is a drill": "이 선언에는 훈련 여부가 적혀 있지 않습니다",

  // The one next step. One heading, and never a list of options.
  "What to do now": "지금 할 일",
  "This group cannot be failed over. Close the fence gap first.":
    "이 그룹은 페일오버할 수 없습니다. 먼저 차단 빈틈을 해결하세요.",
  "Another group has to move first.": "다른 그룹이 먼저 옮겨져야 합니다.",
  "Close this before anything else.": "다른 무엇보다 이것을 먼저 해결하세요.",
  "Declare the disaster. Nothing runs until somebody does, and a second person agrees.":
    "재해를 선언하세요. 누군가 선언하고 두 번째 사람이 동의하기 전에는 아무것도 실행되지 않습니다.",
  "Approve it, naming the loss you are approving.":
    "승인하되, 승인하는 손실이 얼마인지 직접 밝히세요.",
  "Wait for the second person. A failover takes one declaration and one approval, and they are two people.":
    "두 번째 사람을 기다리세요. 페일오버에는 선언 하나와 승인 하나가 필요하며, 그 둘은 서로 다른 사람입니다.",
  "Start the failover.": "페일오버를 시작하세요.",
  "The failover is running. Read the run, and the step it has stopped on.":
    "페일오버가 실행 중입니다. 실행 내역과 멈춰 선 단계를 읽으세요.",
  "This cannot be started by you, now. Read why, and go and find whoever can.":
    "지금 당신은 이것을 시작할 수 없습니다. 사유를 읽고, 시작할 수 있는 사람을 찾으세요.",
  "Nothing to do here now.": "지금 여기서 할 일은 없습니다.",
  "You do not hold the grant for this step. Somebody who holds it has to do it.":
    "이 단계에 필요한 권한이 없습니다. 권한을 가진 사람이 해야 합니다.",

  // What would be lost.
  "What would be lost": "무엇을 잃게 되는가",
  "How much would be lost cannot be read from this group's evidence":
    "이 그룹의 증거로는 얼마나 잃게 되는지 읽을 수 없습니다",
  "The target": "목표",
  "This group has no recovery point target written down": "이 그룹에는 복구 시점 목표가 적혀 있지 않습니다",
  "Against the target": "목표 대비",
  "Already outside it": "이미 목표를 벗어남",
  "Read at": "읽은 시각",
  "What this figure does not cover": "이 수치가 포함하지 않는 것",

  // What stands in the way. Every gap has one next step, including the ones
  // whose next step is that nothing here can close them.
  "What stands in the way": "무엇이 가로막고 있는가",
  "Nothing is open against this plan.": "이 계획에 남아 있는 문제가 없습니다.",
  "Stops this plan": "이 계획을 막음",
  "Should be closed": "해결해야 함",
  "How bad": "심각도",
  "What it is about": "대상",
  "The problem": "문제",
  "What to do about it": "조치",

  // The procedure, and the step there is no way back from. The marker is drawn
  // wherever the procedure is drawn, which is before anybody could have run it.
  "The whole procedure": "절차 전체",
  "The step": "단계",
  "Where this leaves the group": "이 단계 이후 그룹의 상태",
  "If it stops here": "여기서 멈추면",
  "Safe from here": "여기서 해도 되는 것",
  "Not safe from here": "여기서 하면 안 되는 것",
  "[NO WAY BACK AFTER THIS]": "[이 단계 이후 되돌릴 수 없음]",
  "After this step there is no undo. The recovery side will have accepted writes, and the way home is a failback: a different procedure, with its own data loss. Read the whole plan before you start it.":
    "이 단계 이후에는 되돌리기가 없습니다. 복구 측이 쓰기를 받아들인 뒤이므로, 돌아가는 길은 복귀 전환입니다. 복귀 전환은 그 자체의 데이터 유실을 동반하는 별개의 절차입니다. 시작하기 전에 계획 전체를 읽으세요.",
  "Nothing here may be done out of order: the fence comes before the promote, every time.":
    "여기 있는 것은 순서를 바꿔 수행할 수 없습니다. 차단은 언제나 승격보다 먼저입니다.",
  "This failover is past the step there is no way back from. The way home is a failback, which rebuilds the old side from this one and has its own data loss. It is a different procedure and it is not started here.":
    "이 페일오버는 되돌릴 수 없는 단계를 이미 지났습니다. 돌아가는 길은 복귀 전환이며, 복귀 전환은 지금 쪽을 원본 삼아 예전 쪽을 다시 구성하고 그 자체의 데이터 유실을 동반합니다. 별개의 절차이며 여기서 시작하지 않습니다.",
  "Every step has finished. Tell the people waiting what is proven and what is not, in those words.":
    "모든 단계가 끝났습니다. 기다리는 사람들에게 무엇이 증명되었고 무엇이 증명되지 않았는지 그 낱말 그대로 알리세요.",

  // The three procedures over one group.
  Failover: "페일오버",
  "Planned switch": "계획 전환",
  Failback: "복귀 전환",

  // What a declaration names, and where it has got to.
  "The server is gone or unreachable": "서버가 사라졌거나 연결되지 않습니다",
  "The whole primary site is gone": "주 사이트 전체가 사라졌습니다",
  "Going back to the side it came from, now rebuilt":
    "원래 있던 쪽으로 되돌아갑니다. 그쪽은 다시 구성되어 있습니다",
  "A switch made on purpose, with nothing lost": "의도적으로 수행하는 계획 전환이며, 잃는 것이 없습니다",
  "Declared, waiting for a second person": "선언됨, 두 번째 사람을 기다리는 중",
  "Approved, the failover may be started": "승인됨, 페일오버를 시작할 수 있습니다",
  "The failover has been started": "페일오버가 시작되었습니다",
  Withdrawn: "철회됨",
  "Ran out": "유효 기간 만료",
  "Spent: its run has finished": "소진됨: 해당 실행이 끝났습니다",

  // A group that cannot be fenced gets why, and no procedure.
  "There is no plan for this group": "이 그룹에는 계획이 없습니다",
  "Every server that could still be writing this group's data has to be stoppable before there is a failover to run.":
    "이 그룹의 데이터에 아직 쓰기를 할 수 있는 모든 서버를 멈출 수 있어야, 실행할 페일오버가 생깁니다.",
  "Nothing below offers a procedure. A plan that fenced nothing would promote behind a server that is still writing, and two servers writing to one set of data is worse than one server down.":
    "아래에는 절차가 없습니다. 아무것도 차단하지 못하는 계획은 아직 쓰기 중인 서버를 둔 채 승격하게 되며, 한 데이터에 두 서버가 쓰는 것은 서버 한 대가 멈춘 것보다 나쁩니다.",

  // What this plan is about.
  "This plan": "이 계획",
  "The group": "그룹",
  "What this is": "종류",
  "The site it is leaving": "떠나는 사이트",
  "The site it is going to": "향하는 사이트",
  "Stopped on the old side": "예전 쪽에서 중지",
  "Started on the new side": "새 쪽에서 시작",
  "Has to be fenced first": "먼저 차단해야 함",
  "Recovery time target": "복구 시간 목표",

  // Groups that have to move first. One way round: a shared base goes first.
  "Groups that have to move first": "먼저 옮겨져야 하는 그룹",
  "Where it is": "현재 상태",
  "Why this one needs it": "이 그룹이 필요로 하는 이유",
  "What is not ready": "준비되지 않은 것",
  "Not where it needs to be": "있어야 할 상태가 아님",

  // The live declaration.
  "What authorises this": "이것을 승인하는 근거",
  "Where this has got to": "진행 상태",
  "Drill or real": "훈련 여부",
  "What was declared": "선언 내용",
  "Declared by": "선언자",
  "Declared at": "선언 시각",
  "Approved at": "승인 시각",
  "This runs out in": "남은 유효 시간",
  "It has run out": "유효 기간이 지났습니다",
  "What they saw": "본 것",
  "Why they declared it": "선언한 이유",
  "Why the second person agreed": "두 번째 사람이 동의한 이유",
  "Withdrawn by": "철회자",
  "What has changed since it was approved": "승인 이후 달라진 것",
  "Which fact": "항목",
  "It was": "이전",
  "It is now": "현재",
  "Under declaration": "근거 선언",
  "The step it happens at": "해당 단계",
  "Which is": "단계 이름",

  // Declaring, approving and withdrawing.
  "Declare a disaster": "재해 선언",
  "Declare it": "선언",
  "Say what you saw and why you are declaring it. Both are read by the second person.":
    "본 것과 선언하는 이유를 적으세요. 두 번째 사람이 둘 다 읽습니다.",
  "Approve this declaration": "이 선언 승인",
  "Approve it": "승인",
  "Say why you agree. An approval with no words is a second button press and not a second judgement.":
    "동의하는 이유를 적으세요. 사유 없는 승인은 두 번째 판단이 아니라 두 번째 버튼 누름일 뿐입니다.",
  "Read what would be lost and say that you are approving it.":
    "무엇을 잃게 되는지 읽고, 그것을 승인한다고 밝히세요.",
  "An approval with no words is a second button press and not a second judgement.":
    "사유 없는 승인은 두 번째 판단이 아니라 두 번째 버튼 누름일 뿐입니다.",
  "Withdraw this declaration": "이 선언 철회",
  "Withdraw it": "철회",
  "Say why you are taking it back.": "철회하는 이유를 적으세요.",
  "Start the failover": "페일오버 시작",
  "Start it": "시작",
  "Failover plan": "페일오버 계획",
  "Withdraw the declaration": "선언 철회",
  "Download the by-hand steps": "수작업 절차 내려받기",
  "Reading this group's plan": "이 그룹의 계획을 읽는 중",
  "Reading this group's plan…": "이 그룹의 계획을 읽는 중…",
  "Open the run": "실행 열기",
  "Declare a disaster for this group": "이 그룹의 재해 선언",
  "WHAT HAS HAPPENED": "무슨 일이 일어났는가",
  "WHAT YOU SAW": "본 것",
  "WHY YOU ARE DECLARING IT": "선언하는 이유",
  "WHY YOU AGREE": "동의하는 이유",
  "WHY YOU ARE TAKING IT BACK": "철회하는 이유",
  "What you looked at, and what it said. Not what you concluded from it.":
    "무엇을 확인했고 그것이 무엇을 가리켰는지 적습니다. 거기서 내린 결론이 아닙니다.",
  "Why this is a disaster and not something to wait out. A second person reads this before they agree.":
    "이것이 기다려 볼 일이 아니라 재해인 이유를 적습니다. 두 번째 사람이 동의하기 전에 이 내용을 읽습니다.",
  "This is a drill": "이것은 훈련입니다",
  "A drill runs the whole procedure against real hosts. It is marked on every screen, in every message and on every record, and it is never a way to try the real thing out.":
    "훈련은 실제 호스트를 대상으로 절차 전체를 수행합니다. 모든 화면, 모든 메시지, 모든 기록에 훈련임이 표시되며, 실제 상황을 시험 삼아 해 보는 수단이 아닙니다.",
  "I have read this figure and I am approving this much loss:":
    "이 수치를 읽었으며, 다음 만큼의 손실을 승인합니다:",
  seconds: "초",
  "I have read that how much would be lost cannot be known, and I am approving that":
    "얼마나 잃게 되는지 알 수 없다는 것을 읽었으며, 그 상태로 승인합니다",
  "A declaration can be withdrawn until the first change is made to a host. After that there is nothing to withdraw: the change is on the host, and the way back is a procedure of its own.":
    "선언은 호스트에 첫 변경이 가해지기 전까지 철회할 수 있습니다. 그 뒤에는 철회할 것이 없습니다. 변경은 이미 호스트에 있고, 돌아가는 길은 그 자체가 별개의 절차입니다.",
  "The failover run could not be read": "페일오버 실행을 읽지 못했습니다",
  "Failover plan refresh failed": "페일오버 계획 새로 읽기 실패",
  // The drill report and the readiness report (dr-report.js).
  "Own target": "그룹 목표",
  "The copy": "복제본",
  "No date yet": "기한일 없음",
  "As measured": "측정값",
  "Declaration of disaster": "재해 선언 번호",
  "Kind of drill": "훈련 종류",
  "Got to the end": "끝까지 진행됨",
  "Report": "보고서",
  "Reading this report…": "보고서를 읽는 중…",
  "One file that opens and prints with no network": "네트워크 없이 열고 인쇄할 수 있는 파일 하나",
  "Download in Korean": "한국어로 내려받기",
  "Download in English": "영어로 내려받기",
  "Readiness report": "준비 상태 보고서",
  "Read this period": "이 기간 읽기",
  "Recovery report": "재해복구 보고서",
  "report not found": "보고서를 찾을 수 없음",
  "report lookup failed": "보고서 조회 실패",
  "Declared by one person and approved by another": "한 사람이 선언하고 다른 사람이 승인",
  "Stopping the old side from writing": "기존 쪽의 쓰기 중지",
  "Reading how far behind the copy was before the promote": "승격 직전 복제본이 뒤처진 정도 확인",
  "Promoting the recovery side": "복구 쪽 승격",
  "Moving the group's traffic": "그룹 트래픽 전환",
  "Confirming the service from outside its hosts": "호스트 밖에서 서비스 정상 확인",
  "The way home": "원래 쪽으로 복귀",
  "Restoring the copy": "사본 복원",
  "Checking what came back": "복원된 데이터 점검",
  "Restoring at the recovery site": "복구 사이트에서 복원",
  "Removing what was restored": "복원한 데이터 삭제",
  "Carried out": "수행함",
  "On people's word, not measured": "사람이 확인함, 측정 아님",
  "Not known: it was sent and never answered": "알 수 없음: 명령을 보냈으나 응답이 없음",
  "Not carried out": "수행하지 않음",
  "Not part of this drill": "이 훈련에 포함되지 않음",
  "Whether people followed the firm's own manual, call tree and staffing plan is not recorded": "직원이 회사의 행동매뉴얼, 비상연락망, 비상인력 계획을 따랐는지는 기록되지 않습니다",
  "Whether every customer reached the recovery side is not recorded": "모든 고객이 복구 쪽에 접속했는지는 기록되지 않습니다",
  "Whether the result was reported to an authority is not recorded. That is the firm's to do": "결과를 감독당국에 보고했는지는 기록되지 않습니다. 보고는 회사가 할 일입니다",
  "Nothing was switched over to the recovery side": "복구 쪽으로 전환한 것은 없습니다",
  "No address and no traffic was moved": "주소와 트래픽을 옮기지 않았습니다",
  "Stopped by a person": "사람이 중지함",
  "Not finished": "끝나지 않음",
  "Not finished: waiting for a person": "끝나지 않음: 사람의 판단을 기다리는 중",
  "Never sent": "보내지 않음",
  "Stopped before it was sent": "보내기 전에 중지됨",
  "Passed": "통과",
  "Refused by the host, so nothing was restored": "호스트가 거부하여 복원하지 않음",
  "Not known: the host never said how it ended": "알 수 없음: 호스트가 결과를 알려 오지 않음",
  "Reported off by its controller. Nothing read the server itself": "제어기가 꺼졌다고 보고함. 서버 자체를 직접 확인하지는 않음",
  "Whether a server whose controller reported it off was really off: nothing read the server itself": "제어기가 꺼졌다고 보고한 서버가 실제로 꺼져 있었는지. 서버 자체를 직접 확인하지 않았습니다",
  "Not measured: this run had no step that asks the service, because no service check was written for the side it came up on": "측정하지 못함: 새로 올라온 쪽에 서비스 점검이 등록되어 있지 않아, 이 실행에는 서비스를 확인하는 단계가 없었습니다",
  "Proven: held down, and proven on the host": "증명됨: 서비스를 멈춰 두고 호스트에서 확인",
  "On two people's word. Nothing measured it": "두 사람이 확인함. 측정한 것은 없음",
  "Nothing settled this server": "이 서버가 멈췄다는 근거 없음",
  "KloudView counts this drill as the year's switchover drill": "KloudView는 이 훈련을 올해의 재해복구전환훈련으로 셉니다",
  "The emergency drill may include this one. Whether it did is not recorded here": "비상대응훈련에 이 훈련을 포함할 수 있습니다. 실제로 포함했는지는 기록되지 않습니다",
  "Not counted: this was a real failover and not a planned exercise": "세지 않음: 계획한 훈련이 아니라 실제 전환입니다",
  "Not counted: this drill did not get to the end": "세지 않음: 훈련이 끝까지 진행되지 않았습니다",
  "Not counted: a server was never settled, or nothing confirmed the service": "세지 않음: 멈췄다는 근거가 없는 서버가 있거나 서비스 정상 확인이 없습니다",
  "Not counted: this was the way home and not a switch to the recovery side": "세지 않음: 복구 쪽으로의 전환이 아니라 원래 쪽으로의 복귀입니다",
  "Not judged: this grade is asked for a different kind of drill, which is not recorded here": "판단하지 않음: 이 등급에는 다른 종류의 훈련이 요구되며, 그 훈련은 여기에 기록되지 않습니다",
  "Taken, and this group had not been judged yet": "점검표는 있으나 이 그룹은 아직 판정 전",
  "The day's sheet failed": "그날의 점검표 생성 실패",
  "Taken, and this group is not in it": "점검표는 있으나 이 그룹이 없음",
  "No sheet was taken": "점검표 없음",
  "Before this group was recorded": "이 그룹을 등록하기 전",
  "Today's sheet has not been taken yet": "오늘 점검표는 아직 생성 전",
  "Not measured: the restored database gave no time for the point it reached": "측정하지 않음: 복원된 데이터베이스가 도달한 시점의 시각을 알려 주지 않음",
  "Not measured: the point reached is dated after the drill began, so one of the clocks is wrong": "측정하지 않음: 도달한 시점이 시험 시작보다 늦게 찍혀 있어 어느 한쪽 시계가 틀림",
  "Not measured: the copy did not come back": "측정하지 않음: 사본이 복원되지 않음",
  "None set": "정하지 않음",
  "KloudView's own rule": "KloudView 자체 규칙",
  "Inside": "충족",
  "Outside": "미충족",
  "Not known: this server no longer defines the version of the standard this group follows": "알 수 없음: 이 그룹이 따르는 기준 버전이 이 서버에 더는 없음",
  "The firm's own policy, which this product does not hold": "회사 자체 정책이며, 이 제품에는 그 내용이 없음",
  "None: this group names no tier of its standard": "없음: 이 그룹은 기준의 등급을 정하지 않음",
  "The document sets none": "문서에 정한 수치 없음",
  "A requirement of that document": "그 문서의 의무 사항",
  "A figure that document proposes": "그 문서가 제시하는 수치",
  "What it is held against": "비교 기준",
  "Figure": "항목",
  "The group's own target": "그룹이 정한 목표",
  "The published figure and where it is written": "공표된 수치와 출처",
  "Data loss": "데이터 손실",
  "Standard followed": "따르는 기준",
  "Tier": "등급",
  "Frozen. These are the group's figures as they stood at": "고정됨. 다음 시각에 저장된 그룹의 수치입니다:",
  "Can still change. These are the group's figures as they read now": "바뀔 수 있음. 그룹의 현재 수치입니다",
  "Can still change. No copy of the target was kept with this record, so these are the group's figures as they read now": "바뀔 수 있음. 이 기록에는 당시 목표가 저장되어 있지 않아 그룹의 현재 수치를 씁니다",
  "Overdue": "기한 지남",
  "Not due yet": "기한 전",
  "Nothing on record stands as a proof, so there is no date to count from": "증명으로 인정할 기록이 없어 기한을 셀 기준일이 없습니다",
  "Switchover drill": "재해복구전환훈련",
  "None on record": "기록 없음",
  "When the next one falls due": "다음 기한",
  "The last that stands": "마지막으로 인정한 기록",
  "Next due": "다음 기한일",
  "Basis": "근거",
  "Counting a switchover for one year, and a restore drill for 31 days, from the last that stands is KloudView's own rule. Read as of": "마지막으로 인정한 기록부터 전환훈련은 1년, 복구 시험은 31일을 세는 것은 KloudView 자체 규칙입니다. 기준 시각:",
  "This report is read from the records KloudView keeps and nothing else. It does not show that any law or regulation is met, and it does not replace the report the firm itself makes to its authority": "이 보고서는 KloudView에 저장된 기록만 읽어 만들었습니다. 법령이나 규정을 지켰다는 증명이 아니며, 회사가 감독당국에 직접 하는 보고를 대신하지 않습니다",
  "The readiness labels, what stands as a proof and what is overdue are KloudView's own rules and not a published standard. An article is quoted only beside the line it is about": "준비 상태 등급, 증명으로 인정하는 조건, 기한 지남의 기준은 KloudView 자체 규칙이며 공표된 표준이 아닙니다. 조문은 해당하는 항목 옆에만 인용합니다",
  "Every time here is in the zone": "모든 시각의 시간대:",
  "What was rehearsed and what was not": "훈련한 것과 하지 않은 것",
  "Part of a recovery": "복구 단계",
  "In this drill": "이 훈련에서",
  "Never shown by a drill recorded here": "여기에 기록된 훈련으로는 알 수 없는 것",
  "This list of parts is KloudView's own rule": "이 단계 구분은 KloudView 자체 규칙입니다",
  "What is frozen and what can still change": "고정된 내용과 바뀔 수 있는 내용",
  "Part": "내용",
  "Why": "이유",
  "Frozen": "고정",
  "Can still change": "바뀔 수 있음",
  "Not measured: nothing on record declared this, so the clock has no start": "측정하지 않음: 선언 기록이 없어 시작 시각이 없음",
  "Not known: the check that would have ended the measurement was sent and never answered": "알 수 없음: 측정을 끝낼 서비스 확인을 보냈으나 응답이 없음",
  "Not measured: nothing confirmed the service afterwards, so the clock has no end": "측정하지 않음: 이후 서비스 정상 확인이 없어 끝 시각이 없음",
  "Not known: the position check was sent and never answered": "알 수 없음: 복제 위치 확인을 보냈으나 응답이 없음",
  "Not measured: the position check ran and gave no figure": "측정하지 않음: 복제 위치를 확인했으나 수치가 나오지 않음",
  "Not measured: this run had no position check": "측정하지 않음: 이 실행에는 복제 위치 확인이 없음",
  "Not measured: the position check was not carried out": "측정하지 않음: 복제 위치 확인을 수행하지 않음",
  "No target of its own": "그룹이 정한 목표 없음",
  "Published": "공표 수치",
  "No published figure to hold it to": "비교할 공표 수치 없음",
  "Recovery time, as measured": "측정한 복구 시간",
  "Not known whether the primary waited for this copy": "주 서버가 이 복제본의 수신을 기다렸는지 알 수 없음",
  "The primary waited for this copy before it answered": "주 서버가 이 복제본의 수신을 확인한 뒤 응답함",
  "The primary did not wait for this copy, so a write it had already acknowledged may be missing": "주 서버가 이 복제본을 기다리지 않으므로 이미 완료로 응답한 쓰기가 빠져 있을 수 있음",
  "Not recorded": "기록되지 않음",
  "Nothing settled this server, so two servers may have been writing": "이 서버가 멈췄다는 근거가 없어 두 서버가 동시에 썼을 수 있습니다",
  "Some servers were stopped on people's word, which nothing measured": "일부 서버는 사람이 멈췄다고 확인한 것이며 측정한 것은 없습니다",
  "The record does not show two different people behind this": "서로 다른 두 사람이 선언하고 승인했다는 기록이 없습니다",
  "What the old side had and never sent is in no figure here, and cannot be until that server is read directly": "기존 쪽에만 있고 보내지 않은 데이터는 어느 수치에도 들어 있지 않으며, 그 서버를 직접 읽기 전에는 알 수 없습니다",
  "Nothing recorded": "기록 없음",
  "Took": "걸린 시간",
  "Length not known": "걸린 시간 알 수 없음",
  "Then waited for a person": "이후 사람을 기다린 시간",
  "Sent again by a person, times": "사람이 다시 보낸 횟수",
  "Switchover drill report": "재해복구전환훈련 결과 보고서",
  "Failover report": "재해복구 전환 결과 보고서",
  "What this was": "개요",
  "Outcome": "결과",
  "It has not ended": "끝나지 않음",
  "What was measured": "측정 결과",
  "Held against": "비교",
  "From the declaration to the service being confirmed from outside": "재해 선언부터 호스트 밖에서 서비스 정상을 확인할 때까지",
  "How far behind the copy was when it was read, just before the promote": "승격 직전에 읽은, 복제본이 뒤처진 시간",
  "The group's own target is looser than the published figure, so meeting the target would not meet that figure": "그룹이 정한 목표가 공표된 수치보다 느슨하여, 목표를 지켜도 공표된 수치는 지키지 못합니다",
  "Declared": "선언",
  "Nothing on record declared this": "선언 기록 없음",
  "No approval on record": "승인 기록 없음",
  "First server stopped": "첫 서버 중지",
  "Recovery side promoted": "복구 쪽 승격",
  "Service confirmed": "서비스 정상 확인",
  "Where the clock starts and stops is quoted from": "측정의 시작과 끝을 정한 조문:",
  "This group follows that document": "이 그룹은 이 문서를 따릅니다",
  "It is quoted as the definition of the measurement. It is not the rule that binds this group": "측정 방법의 정의로 인용한 것이며, 이 그룹에 적용되는 규정은 아닙니다",
  "What the approver was shown before it started": "시작 전에 승인자에게 보여 준 예상 손실",
  "Behind": "뒤처진 정도",
  "What that leaves out": "이 수치에 빠진 것",
  "No copy was listed with the declaration": "선언에 적힌 복제본이 없습니다",
  "Who declared, approved and acted": "선언자, 승인자, 실행자",
  "Why they approved": "승인 사유",
  "Started by": "실행자",
  "Two different people": "서로 다른 두 사람",
  "The record does not show it": "기록으로 확인되지 않음",
  "The servers that could have been writing": "쓰기가 가능했던 서버",
  "How it was stopped": "멈춘 방법",
  "Recorded evidence": "기록된 근거",
  "No time to give": "시각 없음",
  "This run named no server that had to be stopped": "이 실행에는 멈춰야 할 서버가 지정되지 않았습니다",
  "Proven and attested are kept apart, and an attested server is never counted as proven. That is KloudView's own rule": "측정으로 증명한 것과 사람이 확인한 것을 구분하며, 사람이 확인한 서버를 증명된 것으로 세지 않습니다. KloudView 자체 규칙입니다",
  "Steps that ended without an answer": "응답 없이 끝난 단계",
  "Each of these was sent and nothing ever said what it did. It may have taken effect. Read the host": "아래 단계는 명령을 보냈으나 결과를 알 수 없습니다. 실제로 적용되었을 수 있으니 해당 호스트를 확인하십시오",
  "As recorded": "기록 원문",
  "None. Every step that was sent was answered": "없음. 보낸 단계는 모두 응답을 받았습니다",
  "The yearly drills this group's standard asks for": "이 그룹의 기준이 해마다 요구하는 훈련",
  "This drill": "이 훈련",
  "The standard this group follows names no yearly drill": "이 그룹이 따르는 기준에는 매년 하는 훈련이 없습니다",
  "Whether a drill counts is KloudView's own reading. The firm decides what it reports": "훈련을 셀지는 KloudView의 자체 해석입니다. 무엇을 보고할지는 회사가 정합니다",
  "Every step": "전체 단계",
  "This run has no steps": "이 실행에는 단계가 없습니다",
  "What this report cannot say": "이 보고서로 알 수 없는 것",
  "The run, its steps and its evidence": "실행, 단계, 근거",
  "A run that has ended is not rewritten": "끝난 실행은 다시 쓰지 않습니다",
  "The declaration and the approval": "선언과 승인",
  "They are closed when the run ends": "실행이 끝나면 닫힙니다",
  "The target it is held against": "비교한 목표",
  "It was copied onto the run when the run was created": "실행을 만들 때 함께 저장했습니다",
  "This run is from before the copy was kept, so an edit to the group changes it": "목표를 저장하기 전의 실행이라 그룹을 수정하면 바뀝니다",
  "It is read from the group's later runs": "이후의 실행 기록에서 읽습니다",
  "Overdue or not": "기한 지남 여부",
  "The due date is fixed by the drills up to this one, and today moves past it": "기한일은 이 훈련까지의 기록으로 정해지고, 오늘 날짜가 지나가면 바뀝니다",
  "Server names": "서버 이름",
  "They are what each server is called now": "현재 이름으로 표시합니다",
  "Outside, by the restore alone": "복원 시간만으로 초과",
  "The restore alone is inside. That does not show a whole recovery would be": "복원 시간만 보면 이내입니다. 전체 복구가 이내라는 뜻은 아닙니다",
  "Not measured: no restore that worked was timed": "측정하지 않음: 성공한 복원의 시간이 기록되지 않음",
  "The restore only. The database recovery after it was not timed": "복원 시간만입니다. 이후 데이터베이스 복구 시간은 재지 않았습니다",
  "Not counted as passed: a check failed or the restored data was not proven removed": "통과로 세지 않음: 점검에 실패했거나 복원한 데이터가 지워졌다는 증명이 없음",
  "Restore drill report": "복구 시험 결과 보고서",
  "Why it ended so": "그렇게 끝난 이유",
  "Its site is not recorded": "사이트 기록 없음",
  "Tool and source": "도구와 원본",
  "Copy restored": "복원한 사본",
  "Received by this server": "이 서버가 받은 시각",
  "Record": "기록 번호",
  "Restore time": "복원 시간",
  "Restoring the copy and finishing its recovery. Noticing, deciding, approving and moving traffic are not in it": "사본을 복원하고 데이터베이스 복구를 마칠 때까지입니다. 인지, 결정, 승인, 트래픽 전환 시간은 들어 있지 않습니다",
  "From the moment the copy reached back to, up to the start of the drill. Reading it this way is KloudView's own rule": "사본이 되돌아간 시점부터 시험 시작까지입니다. 이렇게 읽는 것은 KloudView 자체 규칙입니다",
  "Not measured": "측정하지 않음",
  "Data restored": "복원한 데이터",
  "bytes": "바이트",
  "Not timed": "재지 않음",
  "Who asked for it and who approved it": "요청자와 승인자",
  "Asked for by": "요청자",
  "None: it was started on the host itself": "없음: 호스트에서 직접 시작함",
  "None was recorded, and this group's standard asks for one": "기록 없음. 이 그룹의 기준에서는 필요합니다",
  "Not asked of this group": "이 그룹에는 요구되지 않음",
  "What was checked": "점검 결과",
  "What it shows, as the host recorded it": "의미 (호스트 기록 원문)",
  "No check was recorded": "기록된 점검이 없습니다",
  "Removed, and read back as gone": "삭제했고, 없는 것을 다시 읽어 확인함",
  "The drill's own record": "시험 기록",
  "The host can send it again, for example after a later clean-up": "호스트가 다시 보낼 수 있습니다. 예를 들어 나중에 데이터를 지운 뒤입니다",
  "The host can send its record again, for example after a later clean-up": "호스트가 기록을 다시 보낼 수 있습니다. 예를 들어 나중에 데이터를 지운 뒤입니다",
  "The switches held": "실시한 전환",
  "The restore drills held": "실시한 복구 시험",
  "What it requires": "요구 내용",
  "The check": "점검 항목",
  "Its result": "결과",
  "Rule it rests on": "기준이 된 조문·규칙",
  "It was copied onto the drill when the drill was first reported": "시험이 처음 보고될 때 함께 저장했습니다",
  "This drill is from before the copy was kept, so an edit to the group changes it": "목표를 저장하기 전의 시험이라 그룹을 수정하면 바뀝니다",
  "No time was recorded with this": "시각 기록 없음",
  "About": "대상",
  "Bears on": "관련 상황",
  "Frozen. From the sheet of": "고정됨. 점검표 날짜:",
  "taken at": "생성 시각:",
  "Can still change. As it stands now, judged at": "바뀔 수 있음. 현재 상태이며 판정 시각:",
  "Can it be recovered": "복구할 수 있는가",
  "No day of this period holds a judgement of this group, so this report gives no verdict": "이 기간에는 이 그룹을 판정한 날이 없어 판정을 싣지 않습니다",
  "The last day of the period holds no judgement of this group, so this is the last day that does": "기간의 마지막 날에는 이 그룹의 판정이 없어, 판정이 있는 마지막 날의 내용을 싣습니다",
  "If this happens": "상황",
  "What was judged": "판정한 항목",
  "These five labels and their order are KloudView's own rules, not an official standard": "다섯 가지 등급과 순서는 KloudView 자체 규칙이며 공식 표준이 아닙니다",
  "Findings about servers outside your scope are left out. The verdicts still count them. Left out": "열람 범위 밖 서버에 관한 내용은 뺐습니다. 판정에는 반영되어 있습니다. 뺀 건수",
  "What was found, and what to do next": "발견한 내용과 다음 할 일",
  "Nothing was found against this group": "이 그룹에서 발견한 문제가 없습니다",
  "How the verdict changed": "판정의 변화",
  "Day by day, from the daily sheets": "일일 점검표로 본 날짜별 판정",
  "Days": "날짜",
  "How many": "일수",
  "By event": "상황별",
  "Days signed off": "확인 서명한 일수",
  "Days of this period with no judgement of this group": "이 기간 중 이 그룹의 판정이 없는 일수",
  "The moments a verdict moved": "판정이 바뀐 시각",
  "Became": "바뀐 판정",
  "Already so when the period began": "기간 시작 때 이미 이 상태",
  "No change is kept from this period": "이 기간의 변경 기록이 없습니다",
  "Changes in what was found that moved no verdict": "판정은 그대로이고 세부 내용만 바뀐 횟수",
  "This list is not whole. Only a group's newest changes are kept, and older ones of this period may be gone": "이 목록은 완전하지 않습니다. 그룹마다 최근 변경만 보관하므로 이 기간의 오래된 변경이 빠졌을 수 있습니다",
  "Kept from": "보관 시작 시각:",
  "It had not ended when this report was read as of": "보고서 기준 시각까지 끝나지 않음",
  "Stands as a proof": "증명으로 인정",
  "Does not stand as a proof": "증명으로 인정하지 않음",
  "On people's word": "사람이 확인",
  "Not settled": "근거 없음",
  "Steps without an answer": "응답 없는 단계",
  "This is the way home": "이 실행이 복귀임",
  "Not on record by then": "그때까지 기록 없음",
  "Left out because they are outside your scope": "열람 범위 밖이라 뺀 건수",
  "The drills held": "실시한 훈련",
  "Switches": "전환",
  "Which": "구분",
  "Servers, steps and the way home": "서버, 단계, 복귀",
  "None on record in this period": "이 기간의 기록이 없습니다",
  "Where": "장소",
  "A drill belongs to the period it was declared or started in, and is held against the target the group had then. That is KloudView's own rule": "훈련은 선언하거나 시작한 날의 기간에 넣고, 당시 그룹의 목표와 비교합니다. KloudView 자체 규칙입니다",
  "Asked every year and not recorded by KloudView, so whether it was done is not known here": "해마다 요구되지만 KloudView에는 기록되지 않아 실시 여부를 알 수 없습니다",
  "What was not checked": "확인하지 않은 것",
  "None of these is counted as passing": "아래 항목은 어느 것도 통과로 세지 않습니다",
  "Question": "항목",
  "Whether a verdict moved and moved back between two evaluations is not seen": "두 번의 판정 사이에 바뀌었다가 되돌아온 것은 보이지 않습니다",
  "Recovery readiness report": "재해복구 준비 상태 보고서",
  "Period": "기간",
  "State of the period": "기간 상태",
  "Over": "종료",
  "Still running. It includes today, so this report will read differently later": "진행 중. 오늘이 들어 있어 나중에 읽으면 내용이 달라집니다",
  "The target changed inside this period, on": "이 기간 중 목표가 바뀐 날짜",
  "The daily sheets": "일일 점검표",
  "A day can be taken again only on that day": "점검표는 그날에만 다시 생성할 수 있습니다",
  "The verdict this report opens with": "보고서 첫머리의 판정",
  "It is from a daily sheet": "일일 점검표의 판정입니다",
  "The period includes today": "기간에 오늘이 들어 있습니다",
  "What a drill came to after the period is left out": "기간 이후에 나온 훈련 결과는 싣지 않습니다",
  "Only a group's newest 100 changes are kept, so old ones drop off this list": "그룹마다 최근 변경 100건만 보관하므로 오래된 것은 목록에서 빠집니다",
  "A day can be signed after it is over": "날짜가 지난 뒤에도 서명할 수 있습니다",
  "What you may see": "열람 범위",
  "It follows the grants you hold now": "지금 가진 권한에 따라 정해집니다",
  "Switch over to the recovery centre for real at least once a year.": "매년 1회 이상 재해복구센터로 실제 전환합니다.",
  "Run an emergency response drill once a year and report the result to the Financial Services Commission.": "연 1회 비상대응훈련을 하고 그 결과를 금융위원회에 보고합니다.",
  "Drill every year, by the system's grade: a real cutover for A1 and A2, a tabletop for A3 with a simulation at least every three years, and for A4 a tabletop that includes restoring the remotely vaulted data.": "시스템 등급에 따라 매년 훈련합니다. A1·A2는 실전환, A3은 도상훈련(3년에 1회 이상 모의훈련), A4는 원격지 소산 데이터 복구를 포함한 도상훈련입니다.",
  "Switch this group over for real at least once a year. No document this group follows asks it of this group.": "이 그룹을 1년에 한 번 이상 실제로 전환합니다. 이 그룹이 따르는 문서가 요구하는 것은 아닙니다.",
  "Restore a backup of this group and check it, at least monthly.": "이 그룹의 백업을 매월 한 번 이상 복원하고 점검합니다.",
};

// Patterns for text nodes that embed dynamic values (numbers, timestamps) and
// therefore cannot be matched by an exact dictionary key. Applied only after an
// exact lookup misses. Each entry maps a RegExp to a builder over its matches.
// A connectivity alert summary is assembled on the server from fixed segments
// joined by "; ", in combinations that depend on what was observed. Translating
// each segment on its own covers every combination without one regex per shape.
// Go renders a duration as "1m58s"; Korean reads it as time, not as tokens.
const koDuration = (value) =>
  value
    .replace(/(\d+)h/, "$1시간 ")
    .replace(/(\d+)m(?!s)/, "$1분 ")
    .replace(/([\d.]+)s/, "$1초")
    .trim();

const ALERT_SUMMARY_SEGMENTS = [
  [
    /^last seen (.+), final cpu ([\d.]+)% memory ([\d.]+)% disk ([\d.]+)%$/,
    (m) => `마지막 수신 ${m[1]}, 최종 CPU ${m[2]}% 메모리 ${m[3]}% 디스크 ${m[4]}%`,
  ],
  [/^last seen (.+)$/, (m) => `마지막 수신 ${m[1]}`],
  [
    /^no other node went silent — suspect this host$/,
    () => "동시에 중단된 노드 없음 — 이 호스트 자체 문제로 추정",
  ],
  [
    /^(\d+) other nodes went silent within (.+) — suspect shared power or network$/,
    (m) =>
      `${koDuration(m[2])} 이내 다른 노드 ${m[1]}대도 중단 — 전원·네트워크 공통 장애로 추정`,
  ],
  [/^reporting resumed after (.+)$/, (m) => `${koDuration(m[1])} 후 보고 재개`],
];

function translateAlertSummary(text) {
  const parts = text.split("; ");
  const translated = parts.map((part) => {
    for (const [re, build] of ALERT_SUMMARY_SEGMENTS) {
      const match = re.exec(part);
      if (match) return build(match);
    }
    return part;
  });
  // Undefined leaves the original in place, rather than reporting a translation
  // that changed nothing.
  return translated.some((part, i) => part !== parts[i])
    ? translated.join("; ")
    : undefined;
}

// The map header's figure names, for its sparkline tooltips.
const MAP_FIGURE_KO = { CPU: "CPU", MEM: "메모리", DSK: "디스크", "NET↓": "네트워크↓", "NET↑": "네트워크↑" };
const patterns = [
  // The one next step of a failover that is running. The step's number is in
  // the sentence because it is the number the person reads off the run beside
  // it, so the sentence carries a figure and is matched rather than keyed.
  [/^Read step (\d+) and what it has answered\.$/, (m) => `${m[1]}단계와 그 단계가 답한 내용을 읽으세요.`],
  [/^Clock (.+) ahead of the server$/, (m) => `시계가 서버보다 ${m[1]} 빠름`],
  [/^Clock (.+) behind the server$/, (m) => `시계가 서버보다 ${m[1]} 느림`],
  [/^(\d+) hosts will run this$/, (m) => `호스트 ${m[1]}대에서 실행됩니다`],
  [/^Every connected node \((\d+)\)$/, (m) => `연결된 모든 노드 (${m[1]})`],
  [/^(\d+) succeeded · (\d+) failed · (\d+) dispatched · (\d+) queued · (\d+) canceled · (\d+) hosts$/, (m) => `성공 ${m[1]} · 실패 ${m[2]} · 전달 ${m[3]} · 대기 ${m[4]} · 취소 ${m[5]} · 전체 ${m[6]}대`],
  [/^(\d+) at a time · stop after (\d+) failures · by (.+)$/, (m) => `동시 ${m[1]}대 · 실패 ${m[2]}건 초과 시 중단 · 요청자 ${m[3]}`],
  [/^Select all (\d+) matching$/, (m) => `조건에 맞는 ${m[1]}개 모두 선택`],
  [/^(\d+) updated$/, (m) => `${m[1]}개 변경`],
  [/^(\d+) updated, (\d+) failed: (.+)$/, (m) => `${m[1]}개 변경, ${m[2]}개 실패: ${m[3]}`],
  [/^Applies to (\d+) resources\. A key the agent reports as a label is set again on its next heartbeat\.$/, (m) => `리소스 ${m[1]}개에 적용됩니다. 에이전트가 라벨로 보고하는 키는 다음 heartbeat에서 다시 설정됩니다.`],
  [/^Deletes (\d+) manually added resources\.$/, (m) => `수동으로 추가한 리소스 ${m[1]}개를 삭제합니다.`],
  [/^(\d+) agent-discovered resources are skipped; remove their agent instead\.$/, (m) => `에이전트가 발견한 리소스 ${m[1]}개는 건너뜁니다. 해당 에이전트를 삭제하세요.`],
  [/^Removes (\d+) offline agent records with their resources and metrics\. A host that comes back has to enrol again\.$/, (m) => `오프라인 에이전트 기록 ${m[1]}개와 리소스, 메트릭을 삭제합니다. 다시 돌아온 호스트는 재등록해야 합니다.`],
  [/^Include (\d+) workloads on this host$/, (m) => `이 호스트의 워크로드 ${m[1]}개 포함`],
  [/^Ends the window naming this resource now\. Its alert rules resume evaluation\.$/, () => "이 리소스를 지정한 유지보수 기간을 지금 종료합니다. 알림 규칙 평가가 다시 시작됩니다."],
  [/^Ends (\d+) windows naming this resource now\. Its alert rules resume evaluation\.$/, (m) => `이 리소스를 지정한 유지보수 기간 ${m[1]}개를 지금 종료합니다. 알림 규칙 평가가 다시 시작됩니다.`],
  [/^(.+) \+ (\d+) more$/, (m) => `${m[1]} 외 ${m[2]}개`],
  [/^At least (.+) went between guests on this host without reaching an uplink\.$/, (m) => `최소 ${m[1]}는 업링크를 거치지 않고 이 호스트의 게스트끼리 오갔습니다.`],
  [/^(\d+) more$/, (m) => `외 ${m[1]}개`],
  [/^(.+) in · (.+) out$/, (m) => `수신 ${m[1]} · 송신 ${m[2]}`],
  [
    /^No agent can take (.+)$/,
    (m) => `${m[1]}을 받을 수 있는 에이전트가 없습니다`,
  ],
  [
    /^the published build is not signed, so nothing is being served; publish a signed (.+) or change the target$/,
    (m) => `배포된 빌드에 서명이 없으므로 아무것도 제공되지 않습니다. 서명된 ${m[1]}을 배포하거나 목표 버전을 변경하세요`,
  ],
  [
    /^the published build is (.+), so nothing is being served; publish (.+) or change the target$/,
    (m) => `배포된 빌드가 ${m[1]}이므로 아무것도 제공되지 않습니다. ${m[2]}을 배포하거나 목표 버전을 변경하세요`,
  ],
  [
    /^(\d+) of (\d+) agents have not taken (.+)$/,
    (m) => `${m[2]}대 중 ${m[1]}대가 ${m[3]}을 받지 않았습니다`,
  ],
  [/^Every agent is on (.+)$/, (m) => `모든 에이전트가 ${m[1]}입니다`],
  [
    /^(\d+) of (\d+) agents are on (.+)$/,
    (m) => `${m[2]}대 중 ${m[1]}대가 ${m[3]}입니다`,
  ],
  [/^Share of (\d+) vCPU$/, (m) => `vCPU ${m[1]}개 대비`],
  [/^Show (\d+) before it was declared$/, (m) => `선언 전 ${m[1]}건 보기`],
  [/^Show (\d+) checks$/, (m) => `확인 작업 ${m[1]}건 보기`],
  [/^Hide (\d+) checks$/, (m) => `확인 작업 ${m[1]}건 숨기기`],
  [/^Hide (\d+) before it was declared$/, (m) => `선언 전 ${m[1]}건 숨기기`],
  [
    /^Fires when (.+) stays (>=|<=|>|<) (.+) for (.+)$/,
    (m) => `${ko[m[1]] ?? m[1]}이(가) ${m[4]} 동안 ${m[3]} ${{ ">": "초과", ">=": "이상", "<": "미만", "<=": "이하" }[m[2]]}이면 발동`,
  ],
  [
    /^Fires when (.+) rose by more than (.+) since the previous sample, for (.+)$/,
    (m) => `${ko[m[1]] ?? m[1]}이(가) 직전 샘플보다 ${m[2]} 넘게 늘어난 상태가 ${m[3]} 동안 이어지면 발동`,
  ],
  [
    /^Fires when (.+) within (\S+) is (>=|<=|>|<) (.+)$/,
    (m) => `${m[2]} 동안 ${ko[m[1]] ?? m[1]}이(가) ${m[4]} ${{ ">": "초과", ">=": "이상", "<": "미만", "<=": "이하" }[m[3]]}이면 발동`,
  ],
  [
    /^Fires when any of (.+) is not (active|running|listening|mounted) for (.+)$/,
    (m) =>
      `${m[1]} 중 하나라도 ${m[3]} 동안 ${{ active: "active가 아니면", running: "실행 중이 아니면", listening: "수신 대기하지 않으면", mounted: "마운트되어 있지 않으면" }[m[2]]} 발동`,
  ],
  [/^Fires when any of (.+) does not hold its expected value for (.+)$/, (m) => `${m[1]} 중 하나라도 ${m[2]} 동안 기대값과 다르면 발동`],
  // A sysctl alert's summary: "sysctl vm.swappiness is 60, expected 10".
  [/^sysctl (\S+) is not in this kernel, expected (.+)$/, (m) => `커널 파라미터 ${m[1]}: 커널에 이 키가 없음 (기대값 ${m[2]})`],
  [/^sysctl (\S+) is (.+), expected (.+)$/, (m) => `커널 파라미터 ${m[1]}: 현재값 ${m[2]}, 기대값 ${m[3]}`],
  // A process, port or mount alert's summary: "port tcp/3306 is absent".
  [
    /^(process|port|mount) (.+) is (present|absent)$/,
    (m) => `${{ process: "프로세스", port: "포트", mount: "마운트" }[m[1]]} ${m[2]}: ${m[3] === "present" ? "있음" : "없음"}`,
  ],
  // A service alert's summary: "mysql.service is inactive (activating/auto-restart)".
  [
    /^(\S+\.service) is (active|failed|inactive|absent)( \(.+\))?$/,
    (m) => `${m[1]}: ${{ active: "활성", failed: "실패", inactive: "비활성", absent: "없음" }[m[2]]}${m[3] || ""}`,
  ],
  [
    /^Fires when a VM is crashed, or shut off or paused by a host fault, for (.+)$/,
    (m) => `VM이 ${m[1]} 동안 크래시 상태이거나 호스트 장애로 꺼짐·일시정지 상태이면 발동`,
  ],
  // A vm-state alert's summary: "web-01 is shut off (crashed)".
  [
    /^(.+) is (shut off|paused|crashed)( \(\w+\))?$/,
    (m) => `${m[1]}: ${{ "shut off": "꺼짐", paused: "일시정지", crashed: "크래시" }[m[2]]}${m[3] || ""}`,
  ],
  [/^Alerts during · (.+)$/, (m) => `무음 기간의 알림 · ${m[1]}`],
  [/^Change history · (.+)$/, (m) => `변경 이력 · ${m[1]}`],
  [/^Agent stopped reporting: (.+)$/, (m) => `에이전트 보고 중단: ${m[1]}`],
  [/^last seen .+/, (m) => translateAlertSummary(m.input)],
  [/^Maximum (.+)$/, (m) => `최대 ${m[1]}`],
  [/^All nodes (\d+)$/, (m) => `전체 노드 ${m[1]}`],
  [/^All (\d+)$/, (m) => `전체 ${m[1]}`],
  [/^Node (\d+)$/, (m) => `노드 ${m[1]}`],
  [/^Manage members · (.+)$/, (m) => `멤버 관리 · ${m[1]}`],
  [
    /^(All units|System|Authentication|Kernel) · (.+)$/,
    (m) => `${ko[m[1]] ?? m[1]} · ${m[2]}`,
  ],
  // Filter chips of the incident form's pickers: a status or kind, then a count.
  [
    /^(Firing|Acknowledged|Silenced|Resolved|Gone) (\d+)$/,
    (m) => `${ko[m[1]]} ${m[2]}`,
  ],
  [/^Hypervisor (\d+)$/, (m) => `하이퍼바이저 ${m[1]}`],
  [/^(\d+) shown · (\d+) selected$/, (m) => `${m[1]}개 표시 · ${m[2]}개 선택`],
  [/^Container (\d+)$/, (m) => `컨테이너 ${m[1]}`],
  [/^VM (\d+)$/, (m) => `VM ${m[1]}`],
  [/^Process (\d+)$/, (m) => `프로세스 ${m[1]}`],
  [/^(\d+) of (\d+)$/, (m) => `${m[2]}개 중 ${m[1]}개`],
  [/^(\d+) of (\d+) · (\d+) not reporting usage$/, (m) => `${m[2]}개 중 ${m[1]}개 · ${m[3]}개 사용량 미보고`],
  [/^([\d.]+)% in use$/, (m) => `${m[1]}% 사용 중`],
  [/^(\d+) active alerts$/, (m) => `활성 알림 ${m[1]}건`],
  [/^Execution · (.+)$/, (m) => `실행 · ${m[1]}`],
  [/^Last update (.+)$/, (m) => `최종 갱신 ${m[1]}`],
  [/^Page (\d+) of (\d+)$/, (m) => `${m[1]} / ${m[2]} 페이지`],
  // A time from formatDateTime: digits and separators only, in both languages.
  [/^Observed (\d[\d/.,: ]*\d)$/, (m) => `수집 시각 ${m[1]}`],
  [/^Expires (\d[\d/.,: ]*\d)$/, (m) => `만료 ${m[1]}`],
  [/^to (\d[\d/.,: ]*\d)$/, (m) => `~ ${m[1]}`],
  [/^(\d+) shown$/, (m) => `${m[1]}개 표시`],
  // A fleet chart's caption: hosts in the newest point, its bucket, the peak.
  [
    /^(?:(\d+) hosts · )?([15])-minute average(?: · peak (.+))?$/,
    (m) => [m[1] && `호스트 ${m[1]}개`, `${m[2]}분 평균`, m[3] && `최대 ${m[3]}`].filter(Boolean).join(" · "),
  ],
  [/^(\d+) resources monitored$/, (m) => `모니터링 중인 리소스 ${m[1]}개`],
  [/^(\d+) warnings? across the fleet$/, (m) => `전체 인프라 경고 ${m[1]}건`],
  [/^Of host cores · busiest ([\d.]+)%$/, (m) => `호스트 코어 대비 · 최고 ${m[1]}%`],
  [/^Of host memory · busiest ([\d.]+)%$/, (m) => `호스트 메모리 대비 · 최고 ${m[1]}%`],
  [/^Mean across hosts · fullest ([\d.]+)%$/, (m) => `호스트 평균 · 최고 ${m[1]}%`],
  [/^([▲▼→]) ([+-][\d.]+) pp$/, (m) => `${m[1]} ${m[2]}%p`],
  [/^Change since (.+), in percentage points$/, (m) => `${m[1]} 이후 변화(%p)`],
  [
    /^Only logins and kernel activity stream in as lines\. The counts beside the list are every entry the node logged in this window — read the rest from the node\.(?: Held since (.+)\.| Kept for (\d+) days\.)?$/,
    (m) =>
      `로그인과 커널 활동만 줄 단위로 들어옵니다. 목록 옆의 개수는 이 구간에 노드가 기록한 모든 항목이며, 나머지는 노드에서 읽어 오세요.${m[1] ? ` ${m[1]}부터 보관 중입니다.` : m[2] ? ` ${m[2]}일 동안 보관합니다.` : ""}`,
  ],
  [/^Last (\d+) days$/, (m) => `최근 ${m[1]}일`],
  [/^(\d+)–(\d+) of (\d+)$/, (m) => `${m[3]}개 중 ${m[1]}–${m[2]}`],
  [/^(\d+) of (\d+) match$/, (m) => `${m[2]}개 중 ${m[1]}개 일치`],
  // An agent's granted capabilities arrive as one comma-separated text node.
  // Every name an agent can report has to be here: a list holding one that is
  // not leaves the whole cell in English, which is what services and
  // protection -- reported by every agent there is -- did until now.
  [
    /^(inventory|metrics|services|protection|terminal|logs|runbook_safe|runbook|actuator)(, (inventory|metrics|services|protection|terminal|logs|runbook_safe|runbook|actuator))*$/,
    (m) => m[0].split(", ").map((word) => ko[word] ?? word).join(", "),
  ],
  [/^(\d+) critical · (\d+) active incidents?$/, (m) => `심각 ${m[1]}건 · 진행 중 장애 ${m[2]}건`],
  [
    /^(\d+) critical · (\d+) active incidents? · (\d+) alerts? silenced$/,
    (m) => `심각 ${m[1]}건 · 진행 중 장애 ${m[2]}건 · 무음 처리된 알림 ${m[3]}건`,
  ],
  [
    /^(\d+) warnings? across the fleet · (\d+) alerts? silenced$/,
    (m) => `전체 경고 ${m[1]}건 · 무음 처리된 알림 ${m[2]}건`,
  ],
  [
    /^(\d+) alerts? silenced · the condition is still there$/,
    (m) => `무음 처리된 알림 ${m[1]}건 · 조건은 여전히 유지되고 있습니다`,
  ],
  [/^peak (.+)$/, (m) => `최대 ${m[1]}`],
  [/^([\d.]+) \/ (\d+) cores · (\d+) free$/, (m) => `${m[1]} / ${m[2]} 코어 · ${m[3]} 여유`],
  [/^(\d+) cores · (.+)$/, (m) => `${m[1]} 코어 · ${m[2]}`],
  [/^(\d+) cores$/, (m) => `${m[1]} 코어`],
  [/^(\d+) nodes · (\d+) cores · (.+)$/, (m) => `노드 ${m[1]} · 코어 ${m[2]} · ${m[3]}`],
  [/^(\d+) nodes$/, (m) => `노드 ${m[1]}개`],
  [/^and (\d+) more$/, (m) => `외 ${m[1]}개`],
  [/^(\d+) of them are not in the current filter\.$/, (m) => `이 중 ${m[1]}개는 현재 필터에 보이지 않는 알림입니다.`],
  [/^Runs on (.+)$/, (m) => `실행 위치: ${m[1]}`],
  [/^(\d+) bindings$/, (m) => `바인딩 ${m[1]}개`],
  [/^(\d+)–(\d+) of (\d+) resources$/, (m) => `리소스 ${m[3]}개 중 ${m[1]}–${m[2]}`],
  [/^(\d+)–(\d+) of (\d+)$/, (m) => `${m[3]}개 중 ${m[1]}–${m[2]}`],
  [/^confidence (low|medium|high)$/, (m) => `신뢰도 ${{ low: "낮음", medium: "보통", high: "높음" }[m[1]]}`],
  [
    /^Reaches (\d+)% in (?:~)?(.+)$/,
    (m) => `${m[2]} 후 ${m[1]}% 도달`,
  ],
  [/^~(\d+) days$/, (m) => `약 ${m[1]}일`],
  [/^~(\d+) months$/, (m) => `약 ${m[1]}개월`],
  [/^([▲▼→]) ([+-]?[\d.]+%\/day)$/, (m) => `${m[1]} ${m[2].replace("/day", "/일")}`],
  [/^last (\d+)h · headroom line (\d+)% \(CPU \/ Memory \/ Disk\)$/, (m) => `최근 ${m[1]}시간 · 여유선 ${m[2]}% (CPU / 메모리 / 디스크)`],
  [
    /^Expires at (.+?)(?: · host (.+?))?(?: · from (.+?))?$/,
    (m) =>
      `만료 ${m[1]}${m[2] ? ` · 호스트 ${m[2]}` : ""}${m[3] ? ` · 대역 ${m[3]}` : ""}`,
  ],
  [
    /^Status changed to (declared|investigating|mitigating|monitoring|resolved)$/,
    (m) =>
      `상태가 ${{ declared: "선언됨", investigating: "조사 중", mitigating: "완화 중", monitoring: "관찰 중", resolved: "해결됨" }[m[1]]}(으)로 변경됨`,
  ],
  [/^(\d+) samples since (.+)$/, (m) => `${m[2]}부터 ${m[1]}개 표본`],
  [/^([\d.]+) \/ (\d+) cores$/, (m) => `${m[1]} / ${m[2]} 코어`],
  [/^(.+) · Observed (.+)$/, (m) => `${m[1]} · 수집 시각 ${m[2]}`],
  [
    /^Session (\S+) · Approved by (.+)$/,
    (m) => `세션 ${m[1]} · 승인자 ${m[2]}`,
  ],
  [/^(\d+) of (\d+)$/, (m) => `${m[2]}건 중 ${m[1]}건`],
  [/^Saturated (\d+)$/, (m) => `포화 ${m[1]}`],
  [/^Busy (\d+)$/, (m) => `바쁨 ${m[1]}`],
  [/^Idle (\d+)$/, (m) => `유휴 ${m[1]}`],
  [/^(\d+) of (\d+) nodes$/, (m) => `노드 ${m[2]}개 중 ${m[1]}개`],
  [/^(\d+) of (\d+) hosts$/, (m) => `호스트 ${m[2]}개 중 ${m[1]}개`],
  [
    /^(\d+) nodes · (\d+) hypervisors · (\d+) VMs · (\d+) containers$/,
    (m) => `노드 ${m[1]} · 하이퍼바이저 ${m[2]} · VM ${m[3]} · 컨테이너 ${m[4]}`,
  ],
  // A map group's header, broken into pieces by the small charts between its
  // figures. The leading "·" keeps these off the node tiles' own labels.
  [/^(\d+) hosts · CPU (.+)%$/, (m) => `호스트 ${m[1]} · CPU ${m[2]}%`],
  [/^· MEM (.+)%$/, (m) => `· 메모리 ${m[1]}%`],
  [/^· DSK (.+)%$/, (m) => `· 디스크 ${m[1]}%`],
  [/^· NET↓ (.+)$/, (m) => `· 네트워크↓ ${m[1]}`],
  [/^· NET↑ (.+)$/, (m) => `· 네트워크↑ ${m[1]}`],
  [
    /^(\d+) hosts · CPU (.+)% · MEM (.+)% · DSK (.+)% · NET↓ (.+) · NET↑ (.+)$/,
    (m) =>
      `호스트 ${m[1]} · CPU ${m[2]}% · 메모리 ${m[3]}% · 디스크 ${m[4]}% · 네트워크↓ ${m[5]} · 네트워크↑ ${m[6]}`,
  ],
  // A map sparkline's tooltip: its range over the hour and the scale it is drawn on.
  [
    /^(CPU|MEM|DSK|NET↓|NET↑) last hour (.+)–(.+) · scale 0–100% · dashed line (\d+)%$/,
    (m) => `${MAP_FIGURE_KO[m[1]]} 최근 1시간 ${m[2]}–${m[3]} · 눈금 0–100% · 점선 ${m[4]}%`,
  ],
  [
    /^(CPU|MEM|DSK|NET↓|NET↑) last hour (.+)–(.+) · scale 0 to peak$/,
    (m) => `${MAP_FIGURE_KO[m[1]]} 최근 1시간 ${m[2]}–${m[3]} · 눈금 0부터 최고값까지`,
  ],
  [/^(\d+) visible groups$/, (m) => `그룹 ${m[1]}개`],
  [/^(\d+) unknown$/, (m) => `${m[1]} 알 수 없음`],
  [/^([\d.]+%) coverage$/, (m) => `${m[1]} 커버리지`],
  [/^Showing (\d+) of (\d+) relations$/, (m) => `관계 ${m[2]}개 중 ${m[1]}개 표시`],
  [/^Showing (\d+) of (\d+)$/, (m) => `${m[2]}개 중 ${m[1]}개 표시`],
  [
    /^· (\d+) hosts reporting · (.+)$/,
    (m) => `· 호스트 ${m[1]}개 보고 · ${m[2]}`,
  ],
  // A workload's disk and network cells say what their one figure adds up.
  [/^Read (.+) · written (.+) since start$/, (m) => `시작 이후 읽기 ${m[1]} · 쓰기 ${m[2]}`],
  [/^RX (.+) · TX (.+)$/, (m) => `수신 ${m[1]} · 송신 ${m[2]}`],
  // A judgement sheet's footnote: the coverage floor a day has to clear, and
  // when the day was judged.
  [
    /^A day with less than (\d+(?:\.\d+)?)% of its period collected counts as a failed collection\.$/,
    (m) => `점검 기간의 ${m[1]}% 미만만 수집된 날짜는 수집 실패로 봅니다.`,
  ],
  [/^Generated (.+)\.$/, (m) => `생성 시각 ${m[1]}`],
  // A recovery target, as a protection group writes it: "3 hours", "5
  // minutes", "1 day". The number cannot be a dictionary key, so the unit is
  // translated around it and Korean takes no space before it.
  [
    /^(\d+) (minute|minutes|hour|hours|day|days)$/,
    (m) => `${m[1]}${DURATION_WORDS[m[2]]}`,
  ],
  // How far a MySQL or MariaDB replica is behind its source. The unit is
  // transactions and stays transactions: nothing in either engine says how
  // many bytes lie between two global transaction identifiers.
  [/^(\d+) transactions?$/, (m) => `트랜잭션 ${m[1]}개`],
];

// The units a recovery target is written in, in both numbers.
const DURATION_WORDS = {
  minute: "분",
  minutes: "분",
  hour: "시간",
  hours: "시간",
  day: "일",
  days: "일",
};

// Resolve the Korean form of a trimmed English text node: exact dictionary
// first, then dynamic patterns. Returns undefined when nothing applies.
function translateText(trimmed) {
  const exact = ko[trimmed];
  if (exact !== undefined) return exact;
  for (const [re, build] of patterns) {
    const match = re.exec(trimmed);
    if (match) return build(match);
  }
  return undefined;
}

// Translate a single trimmed English string. Returns the input unchanged when
// the current language is English or there is no Korean entry.
export function t(text) {
  if (lang !== "ko") return text;
  return ko[text] ?? text;
}

// Text written into the DOM after render never passes through
// translateFragment, so it asks for the same dictionary-then-pattern lookup
// the walker would have given it.
export function translateLive(text) {
  if (lang !== "ko") return text;
  return translateText(text) ?? text;
}

const TRANSLATABLE_ATTRS = ["placeholder", "title", "aria-label"];

// Walk a DOM fragment and translate visible text nodes and user-facing
// attributes in place. Leading/trailing whitespace of each text node is
// preserved so inline spacing and layout are unaffected. No-op in English.
export function translateFragment(root) {
  if (lang !== "ko") return;
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const textNodes = [];
  while (walker.nextNode()) textNodes.push(walker.currentNode);
  for (const node of textNodes) {
    if (node.parentElement && node.parentElement.closest("[data-i18n-skip]"))
      continue;
    const raw = node.nodeValue;
    const trimmed = raw.trim();
    if (!trimmed) continue;
    const translated = translateText(trimmed);
    if (translated === undefined) continue;
    const start = raw.indexOf(trimmed);
    node.nodeValue =
      raw.slice(0, start) + translated + raw.slice(start + trimmed.length);
  }
  for (const el of root.querySelectorAll("*")) {
    for (const attr of TRANSLATABLE_ATTRS) {
      const value = el.getAttribute(attr);
      if (value == null) continue;
      const translated = translateText(value.trim());
      if (translated !== undefined) el.setAttribute(attr, translated);
    }
  }
}
