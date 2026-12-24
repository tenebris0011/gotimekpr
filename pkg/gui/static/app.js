"use strict";

const $ = (id) => document.getElementById(id);
const REFRESH_MS = 5000;
let messageTimer;
let refreshTimer;
let optionsEdited = false;
let logRequest = null;

function showMessage(text, isError = false) {
  clearTimeout(messageTimer);
  const el = $("message");
  el.textContent = text;
  el.classList.toggle("danger", isError);
  el.hidden = false;
  if (!isError) messageTimer = setTimeout(() => { el.hidden = true; }, 4000);
}

function formatMinutes(total) {
  if (total < 0) return "Unlimited";
  const h = Math.floor(total / 60);
  const m = total % 60;
  if (h && m) return `${h} h ${m} min`;
  return h ? `${h} h` : `${m} min`;
}

function formatSeconds(total) {
  return total < 60 ? `${total} s` : formatMinutes(Math.floor(total / 60));
}

async function request(path, body) {
  const options = body === undefined ? {} : {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  };
  let res;
  try {
    res = await fetch(path, options);
  } catch {
    throw new Error("gotimekpr is not running. Start it again with: gotimekpr gui");
  }
  if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
  return res;
}

function clock(minutes) {
  return new Date(2000, 0, 1, 0, minutes).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
}

function formatHours(hours) {
  return hours ? `${clock(hours.start)} – ${clock(hours.end)}` : "Any time";
}

function renderDays(list, week, label) {
  if (!list.children.length) {
    for (const day of week) {
      const item = document.createElement("li");
      const label = document.createElement("label");
      const box = document.createElement("input");
      box.type = "checkbox";
      box.name = "day";
      box.value = day.weekday;
      label.append(box, day.name, document.createElement("output"));
      item.append(label);
      list.append(item);
    }
  }
  week.forEach((day, i) => {
    list.children[i].querySelector("output").textContent = label(day);
  });
}

function render(state) {
  const unlimited = state.limitMinutes < 0;
  const limit = state.limitMinutes * 60;
  const status = state.status;

  $("remaining").textContent = status.blocked || (status.leftSeconds < 0 ? "Unlimited"
    : `${formatSeconds(status.leftSeconds)} left${status.bedtime ? ` until ${status.endsAt}` : ""}`);
  $("remaining").classList.toggle("danger", Boolean(status.blocked));
  $("progress").hidden = unlimited;
  $("progress").value = limit > 0 ? Math.min(state.usedSeconds / limit, 1) : 1;
  const allowed = state.hours ? ` · Allowed ${formatHours(state.hours)}` : "";
  $("usage").textContent = `Used ${formatSeconds(state.usedSeconds)} · Limit ${formatMinutes(state.limitMinutes).toLowerCase()}${allowed}`;
  $("today-add").querySelector("button").disabled = unlimited;
  $("add-hint").hidden = !unlimited;

  renderDays($("days"), state.week, (day) => formatMinutes(day.minutes));
  renderDays($("hour-days"), state.week, (day) => formatHours(day.hours));

  const service = state.service;
  const running = service.state === "active";
  $("service-state").textContent = service.error ? "unavailable"
    : !service.installed ? "not installed"
    : running ? "running"
    : service.state === "inactive" ? "stopped" : service.state;
  $("service-error").textContent = service.error || "";
  $("service-error").hidden = !service.error;
  for (const button of document.querySelectorAll("[data-action]")) {
    button.disabled = !service.installed || (button.dataset.action === "start" ? running : !running);
  }
  $("install").textContent = service.installed ? "Reinstall service" : "Install service";
  for (const el of $("options").elements) el.disabled = !service.installed;
  if (!optionsEdited) {
    $("options").elements.noLogout.checked = service.noLogout;
    $("options").elements.debug.checked = service.debug;
  }

  $("version").textContent = `gotimekpr ${state.version} (built ${state.buildDate})`;
}

async function refresh() {
  clearTimeout(refreshTimer);
  try {
    render(await (await request("/api/state")).json());
  } finally {
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => refresh().catch((err) => showMessage(err.message, true)), REFRESH_MS);
  }
}

// change sends a request with the button disabled, then shows the new state.
async function change(button, path, body, done) {
  button.disabled = true;
  let failure;
  try {
    await request(path, body);
    showMessage(done);
  } catch (err) {
    failure = err;
  }
  button.disabled = false;
  try {
    await refresh();
  } catch (err) {
    failure ??= err;
  }
  updateDayButtons();
  if (failure) showMessage(failure.message, true);
  return !failure;
}

function readMinutes(form) {
  const { hours, minutes, unlimited } = form.elements;
  if (unlimited?.checked) return -1;
  return hours.valueAsNumber * 60 + minutes.valueAsNumber;
}

function selectedDays(form) {
  return [...form.querySelectorAll("[name=day]:checked")].map((box) => Number(box.value));
}

function updateDayButtons() {
  $("week-save").disabled = selectedDays($("week")).length === 0;
  $("hours-save").disabled = selectedDays($("hours")).length === 0;
}

function readClock(input) {
  const [h, m] = input.value.split(":").map(Number);
  return h * 60 + m;
}

for (const id of ["today-set", "week"]) {
  const { hours, minutes, unlimited } = $(id).elements;
  unlimited.addEventListener("change", () => {
    hours.disabled = minutes.disabled = unlimited.checked;
  });
}

$("today-set").addEventListener("submit", (e) => {
  e.preventDefault();
  const minutes = readMinutes(e.target);
  if (minutes === 0 && !confirm("A limit of 0 minutes logs the user out right away. Set it?")) return;
  change(e.submitter, "/api/today/set", { minutes }, `Today's limit: ${formatMinutes(minutes).toLowerCase()}`);
});

$("today-add").addEventListener("submit", (e) => {
  e.preventDefault();
  const minutes = readMinutes(e.target);
  change(e.submitter, "/api/today/add", { minutes }, `Added ${formatMinutes(minutes)} to today's limit`);
});

$("week").addEventListener("change", updateDayButtons);
$("week").addEventListener("submit", (e) => {
  e.preventDefault();
  const minutes = readMinutes(e.target);
  if (minutes === 0 && !confirm("A limit of 0 minutes blocks the selected days completely. Set it?")) return;
  change(e.submitter, "/api/week", { minutes, weekdays: selectedDays(e.target) }, "Weekly limits saved");
});

for (const button of document.querySelectorAll("[data-days]")) {
  button.addEventListener("click", () => {
    const days = button.dataset.days.split(",");
    for (const box of button.closest("form").querySelectorAll("[name=day]")) box.checked = days.includes(box.value);
    updateDayButtons();
  });
}

{
  const { start, end, anyTime } = $("hours").elements;
  anyTime.addEventListener("change", () => {
    start.disabled = end.disabled = anyTime.checked;
  });
}

$("hours").addEventListener("change", updateDayButtons);
$("hours").addEventListener("submit", (e) => {
  e.preventDefault();
  const { start, end, anyTime } = e.target.elements;
  let hours = null;
  if (!anyTime.checked) {
    hours = { start: readClock(start), end: readClock(end) || 24 * 60 };
    if (hours.start >= hours.end) {
      showMessage("The start time must come before the end time.", true);
      return;
    }
  }
  change(e.submitter, "/api/hours", { weekdays: selectedDays(e.target), hours }, "Allowed hours saved");
});

for (const button of document.querySelectorAll("[data-action]")) {
  button.addEventListener("click", () => {
    const done = { start: "Daemon started", stop: "Daemon stopped", restart: "Daemon restarted" };
    change(button, `/api/daemon/${button.dataset.action}`, {}, done[button.dataset.action]);
  });
}

$("install").addEventListener("click", (e) => {
  if (!confirm("Install gotimekpr for this user and start the daemon? Limits are enforced while it runs.")) return;
  change(e.target, "/api/install", {}, "Service installed and started");
});

$("options").addEventListener("change", () => { optionsEdited = true; });
$("options").addEventListener("submit", async (e) => {
  e.preventDefault();
  const { noLogout, debug } = e.target.elements;
  const saved = await change(e.submitter, "/api/daemon/options",
    { noLogout: noLogout.checked, debug: debug.checked }, "Daemon options saved");
  if (saved) optionsEdited = false;
});

$("logs").addEventListener("submit", async (e) => {
  e.preventDefault();
  logRequest?.abort();
  const current = logRequest = new AbortController();
  const { lines, follow } = e.target.elements;
  const output = $("log-output");
  output.hidden = false;
  output.textContent = "";
  $("logs-stop").hidden = !follow.checked;
  try {
    const query = new URLSearchParams({ lines: lines.value, follow: follow.checked });
    const res = await fetch(`/api/logs?${query}`, { signal: current.signal });
    if (!res.ok) throw new Error((await res.text()).trim());
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      const atEnd = output.scrollHeight - output.scrollTop - output.clientHeight < 30;
      output.insertAdjacentText("beforeend", value);
      if (atEnd) output.scrollTop = output.scrollHeight;
    }
    if (!output.textContent) output.textContent = "No logs yet.";
  } catch (err) {
    if (err.name !== "AbortError") showMessage(err.message, true);
  } finally {
    if (logRequest === current) $("logs-stop").hidden = true;
  }
});
$("logs-stop").addEventListener("click", () => logRequest?.abort());

$("quit").addEventListener("click", async () => {
  try {
    await request("/api/quit", {});
    clearTimeout(refreshTimer);
    document.querySelector("main").hidden = true;
    $("quit").hidden = true;
    showMessage("gotimekpr has closed. You can close this tab. The daemon is not affected.", true);
    $("message").classList.remove("danger");
  } catch (err) {
    showMessage(err.message, true);
  }
});

refresh().catch((err) => showMessage(err.message, true));
