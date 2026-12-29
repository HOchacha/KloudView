import { state } from "./state.js";

const baseURL = "";

// A file the server hands over as an attachment: the body, and the name the
// server gave it.
export async function apiDownload(path) {
  const response = await fetch(baseURL + path, {
    headers: { "X-KloudView-Subject": state.subject, "X-KloudView-Scope": state.scopePath },
  });
  if (!response.ok) {
    const payload = await response.json().catch(() => null);
    throw new Error(payload?.error?.message || `API ${response.status}`);
  }
  const named = /filename="([^"]+)"/.exec(response.headers.get("Content-Disposition") || "");
  return { blob: await response.blob(), filename: named ? named[1] : "kloudview-export" };
}

export async function api(path, options = {}) {
  let response;
  try {
    response = await fetch(baseURL + path, {
      ...options,
      headers: {
        "Content-Type": "application/json",
        "X-KloudView-Subject": state.subject,
        "X-KloudView-Scope": state.scopePath,
        ...(options.headers || {}),
      },
    });
  } catch (error) {
    // Nothing answered: the only condition that counts as an outage.
    state.apiOnline = false;
    throw error;
  }
  // Any answer, including a refusal, proves the server is up.
  state.apiOnline = true;
  state.lastSyncAt = Date.now();
  // A session that ended elsewhere, to be told apart from an outage.
  if (response.status === 401 && !path.startsWith("/api/v1/auth/login")) {
    window.dispatchEvent(new CustomEvent("kloudview:session-ended"));
  }
  if (!response.ok) {
    const payload = await response.json().catch(() => null);
    const error = new Error(payload?.error?.message || `API ${response.status}`);
    error.status = response.status;
    error.code = payload?.error?.code;
    // An import refused in full lists every reason.
    error.problems = payload?.problems || [];
    // The body the server answered with, for a refusal that is itself a record
    // rather than only a message: a fence the server would not send answers 409
    // with the whole attempt, and what it refused on is exactly what the person
    // in front of it has to read.
    error.payload = payload;
    throw error;
  }
  return response.status === 204 ? null : response.json();
}

export async function apiCollection(path, pageSize = 500) {
  const items = [];
  let cursor = "";
  let total = 0;
  do {
    const separator = path.includes("?") ? "&" : "?";
    const page = await api(
      `${path}${separator}limit=${pageSize}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`,
    );
    items.push(...(page.items || []));
    total = page.total ?? items.length;
    cursor = page.nextCursor || "";
    if (!cursor) break;
  } while (items.length < total);
  return { items, total };
}
