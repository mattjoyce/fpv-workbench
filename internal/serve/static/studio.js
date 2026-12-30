(() => {
  const byId = (id) => document.getElementById(id);

  const DEFAULT_POINTS = [
    { x: 0.0, y: 0.0 },
    { x: 0.25, y: 0.25 },
    { x: 0.5, y: 0.5 },
    { x: 0.75, y: 0.75 },
    { x: 1.0, y: 1.0 },
  ];

  const state = {
    active: false,
    sessions: [],
    sessionId: "",
    clips: [],
    recordingId: "",
    clipDuration: 60,
    t: 2.0,
    profiles: [],
    profilesWritable: false,
    selectedProfileId: "natural",
    working: null,
    dirty: false,
    curveMode: "spline",
    viewMode: "wipe",
    wipePct: 50,
    autoPreview: true,
    previewSeq: 0,
    debounceTimer: null,
    clipBlobUrl: null,
    queueSource: null,
    dragPointIdx: -1,
    queuePollTimer: null,
  };

  function cloneProfile(p) {
    const g = p.grade || {};
    const pts = Array.isArray(g.points)
      ? g.points.map((pt) => ({ x: Number(pt.x), y: Number(pt.y) }))
      : [];
    return {
      id: p.id || "custom",
      label: p.label || p.id || "Custom",
      description: p.description || "",
      mode: p.mode || "full",
      grid: Number.isFinite(p.grid) ? p.grid : 64,
      luma_lo: Number.isFinite(p.luma_lo) ? p.luma_lo : 2.5,
      luma_hi: Number.isFinite(p.luma_hi) ? p.luma_hi : 10,
      osd_restore: p.osd_restore !== false,
      tilt_deg: Number.isFinite(p.tilt_deg) ? p.tilt_deg : 25,
      focal_px: Number.isFinite(p.focal_px) ? p.focal_px : 170,
      grade: {
        id: g.id || p.id || "custom",
        label: g.label || p.label || "Custom",
        description: g.description || p.description || "",
        gamma: Number.isFinite(g.gamma) && g.gamma > 0 ? g.gamma : 1.0,
        contrast: Number.isFinite(g.contrast) && g.contrast > 0 ? g.contrast : 1.0,
        brightness: Number.isFinite(g.brightness) ? g.brightness : 0.0,
        points: pts,
        saturation: Number.isFinite(g.saturation) ? g.saturation : 1.0,
        warmth: Number.isFinite(g.warmth) ? g.warmth : 0.0,
        tint: Number.isFinite(g.tint) ? g.tint : 0.0,
        sharpen: Number.isFinite(g.sharpen) ? g.sharpen : 0.0,
      },
    };
  }

  function showToast(msg) {
    const el = document.createElement("div");
    el.className = "toast";
    el.textContent = msg;
    document.body.append(el);
    window.setTimeout(() => el.remove(), 2600);
  }

  async function apiJSON(url, opts) {
    const res = await fetch(url, opts);
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `${res.status} ${res.statusText}`);
    }
    return data;
  }

  function setTab(mode) {
    const isStudio = mode === "studio";
    state.active = isStudio;
    document.body.classList.toggle("studio-mode", isStudio);
    byId("studio-root").hidden = !isStudio;
    byId("tab-explorer").classList.toggle("active", !isStudio);
    byId("tab-explorer").setAttribute("aria-selected", String(!isStudio));
    byId("tab-studio").classList.toggle("active", isStudio);
    byId("tab-studio").setAttribute("aria-selected", String(isStudio));

    if (isStudio) {
      const expVideo = byId("video");
      if (expVideo && !expVideo.paused) {
        expVideo.pause();
      }
      void enterStudio();
    } else {
      closeQueueStream();
    }
  }

  async function enterStudio(override) {
    await Promise.all([loadSessions(), loadProfiles(), refreshQueueStatus()]);
    connectQueueStream();

    const exp = window.wbExplorer?.getState?.() || null;
    const targetSession = override?.sessionId || state.sessionId || exp?.sessionId || state.sessions[0]?.id || "";
    if (targetSession) {
      await selectSession(targetSession, override?.recordingId || exp?.recordingId || "", override?.t ?? exp?.clipTime);
    }
  }

  async function loadSessions() {
    const data = await apiJSON("/api/sessions");
    state.sessions = Array.isArray(data) ? data : [];
    const sel = byId("st-session");
    const prev = sel.value;
    sel.innerHTML = "";
    for (const s of state.sessions) {
      const opt = document.createElement("option");
      opt.value = s.id;
      opt.textContent = `${(s.at || "").slice(0, 10)}  ${s.title || s.id}`;
      sel.append(opt);
    }
    if (prev && state.sessions.some((s) => s.id === prev)) {
      sel.value = prev;
    }
  }

  async function selectSession(sessionId, preferredRecId, preferredT) {
    state.sessionId = sessionId;
    byId("st-session").value = sessionId;
    const bundle = await apiJSON(`/api/session?id=${encodeURIComponent(sessionId)}`);
    const recs = Array.isArray(bundle.recordings) ? bundle.recordings : [];
    state.clips = recs.filter((r) => r.kind !== "sound").sort((a, b) => (a.start || 0) - (b.start || 0));

    const clipSel = byId("st-clip");
    clipSel.innerHTML = "";
    if (state.clips.length === 0) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "No video clips in session";
      clipSel.append(opt);
      state.recordingId = "";
      byId("st-stage-msg").textContent = "This session has no video clips";
      byId("st-stage-msg").hidden = false;
      return;
    }

    for (const c of state.clips) {
      const opt = document.createElement("option");
      const name = (c.path || c.id).split("/").pop();
      const dur = Number.isFinite(c.duration_s) ? `${c.duration_s.toFixed(1)}s` : "";
      const vers = Array.isArray(c.versions) && c.versions.length > 0
        ? ` [${c.versions.map((v) => v.id).join(", ")}]`
        : "";
      opt.value = c.id;
      opt.textContent = `${name} (${dur})${vers}`;
      clipSel.append(opt);
    }

    const chosen =
      state.clips.find((c) => c.id === preferredRecId) ||
      state.clips.find((c) => c.id === state.recordingId) ||
      state.clips[0];
    selectClip(chosen.id, preferredT);
  }

  function selectClip(recId, preferredT) {
    const clip = state.clips.find((c) => c.id === recId);
    if (!clip) return;
    state.recordingId = clip.id;
    byId("st-clip").value = clip.id;
    state.clipDuration = Number.isFinite(clip.duration_s) && clip.duration_s > 0 ? clip.duration_s : 60;
    const scrub = byId("st-time");
    scrub.max = String(Math.max(0.1, state.clipDuration - 0.05).toFixed(2));
    const nextT = Number.isFinite(preferredT)
      ? Math.max(0, Math.min(state.clipDuration - 0.05, preferredT))
      : Math.min(2.0, state.clipDuration * 0.25);
    setTime(nextT, true);
  }

  function setTime(t, immediate) {
    state.t = Math.max(0, Math.min(Math.max(0, state.clipDuration - 0.05), t));
    byId("st-time").value = state.t.toFixed(2);
    byId("st-time-label").textContent = `${state.t.toFixed(2)}s / ${state.clipDuration.toFixed(1)}s`;
    if (immediate) {
      void renderFramePreview();
    } else {
      schedulePreview();
    }
  }

  async function loadProfiles() {
    const data = await apiJSON("/api/v2/profiles");
    state.profiles = Array.isArray(data.profiles) ? data.profiles : [];
    state.profilesWritable = Boolean(data.writable);

    const sel = byId("st-profile");
    sel.innerHTML = "";
    for (const p of state.profiles) {
      const opt = document.createElement("option");
      opt.value = p.id;
      opt.textContent = p.builtin ? `${p.label} (built-in)` : `${p.label} (${p.id})`;
      sel.append(opt);
    }

    const checks = byId("st-batch-profiles");
    const prevChecked = new Set(
      Array.from(checks.querySelectorAll("input:checked")).map((el) => el.value),
    );
    checks.innerHTML = "";
    for (const p of state.profiles) {
      const lbl = document.createElement("label");
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.value = p.id;
      cb.checked = prevChecked.size > 0 ? prevChecked.has(p.id) : p.id === state.selectedProfileId;
      lbl.append(cb, document.createTextNode(p.id));
      checks.append(lbl);
    }

    const exists = state.profiles.some((p) => p.id === state.selectedProfileId);
    const chosenId = exists ? state.selectedProfileId : state.profiles[0]?.id || "none";
    if (!state.working || !state.dirty) {
      loadProfileIntoEditor(chosenId, false);
    } else {
      sel.value = chosenId;
      syncProfileButtons();
    }
  }

  function loadProfileIntoEditor(id, triggerPreview) {
    const found = state.profiles.find((p) => p.id === id);
    if (!found) return;
    state.selectedProfileId = found.id;
    state.working = cloneProfile(found);
    state.dirty = false;
    state.curveMode = state.working.grade.points.length >= 2 ? "spline" : "simple";
    byId("st-profile").value = found.id;
    syncControlsFromWorking();
    syncProfileButtons();
    if (triggerPreview) {
      schedulePreview(true);
    }
  }

  function syncProfileButtons() {
    const cur = state.profiles.find((p) => p.id === state.selectedProfileId);
    const isCustom = Boolean(cur && !cur.builtin);
    byId("st-dirty").hidden = !state.dirty;
    byId("st-save").disabled = !state.profilesWritable || !isCustom;
    byId("st-save-as").disabled = !state.profilesWritable;
    byId("st-delete").disabled = !state.profilesWritable || !isCustom;
    byId("st-profiles-note").textContent = state.profilesWritable
      ? ""
      : "profiles_dir read-only or unset (saving disabled)";
  }

  function syncControlsFromWorking() {
    const p = state.working;
    if (!p) return;
    byId("st-mode").value = p.mode;
    byId("st-osd").checked = Boolean(p.osd_restore);
    setSlider("st-grid", "st-grid-val", p.grid, (v) => String(Math.round(v)));
    setSlider("st-luma-lo", "st-luma-lo-val", p.luma_lo, (v) => v.toFixed(1));
    setSlider("st-luma-hi", "st-luma-hi-val", p.luma_hi, (v) => v.toFixed(1));
    setSlider("st-tilt", "st-tilt-val", p.tilt_deg, (v) => `${v.toFixed(0)}°`);
    setSlider("st-focal", "st-focal-val", p.focal_px, (v) => `${v.toFixed(0)}px`);

    setSlider("st-sat", "st-sat-val", p.grade.saturation, (v) => v.toFixed(2));
    setSlider("st-warmth", "st-warmth-val", p.grade.warmth, (v) => v.toFixed(1));
    setSlider("st-tint", "st-tint-val", p.grade.tint, (v) => v.toFixed(1));
    setSlider("st-sharpen", "st-sharpen-val", p.grade.sharpen, (v) => v.toFixed(2));

    setSlider("st-gamma", "st-gamma-val", p.grade.gamma || 1.0, (v) => v.toFixed(2));
    setSlider("st-contrast", "st-contrast-val", p.grade.contrast || 1.0, (v) => v.toFixed(2));
    setSlider("st-brightness", "st-brightness-val", p.grade.brightness || 0.0, (v) => v.toFixed(2));

    const isSpline = state.curveMode === "spline";
    byId("st-curve-spline-btn").classList.toggle("active", isSpline);
    byId("st-curve-simple-btn").classList.toggle("active", !isSpline);
    byId("st-simple-tone").hidden = isSpline;
    byId("st-spline-hint").hidden = !isSpline;
    drawToneCurve();
  }

  function setSlider(inputId, outId, val, fmtFn) {
    const el = byId(inputId);
    el.value = String(val);
    byId(outId).textContent = fmtFn(Number(val));
  }

  function markDirty() {
    state.dirty = true;
    syncProfileButtons();
    drawToneCurve();
    if (state.autoPreview) {
      schedulePreview();
    }
  }

  function buildPayloadProfile() {
    const p = cloneProfile(state.working);
    if (state.curveMode === "spline") {
      if (p.grade.points.length < 2) {
        p.grade.points = DEFAULT_POINTS.map((pt) => ({ ...pt }));
      }
      p.grade.gamma = 0;
      p.grade.contrast = 0;
      p.grade.brightness = 0;
    } else {
      p.grade.points = [];
    }
    return p;
  }

  function schedulePreview(immediate) {
    window.clearTimeout(state.debounceTimer);
    if (immediate) {
      void renderFramePreview();
      return;
    }
    state.debounceTimer = window.setTimeout(() => {
      void renderFramePreview();
    }, 220);
  }

  async function renderFramePreview() {
    if (!state.recordingId || !state.working) return;
    const seq = ++state.previewSeq;
    const msg = byId("st-stage-msg");
    msg.textContent = "Rendering frame preview...";
    msg.hidden = false;

    try {
      const data = await apiJSON("/api/v2/studio/preview-frame", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          recording: state.recordingId,
          t: state.t,
          profile: buildPayloadProfile(),
        }),
      });
      if (seq !== state.previewSeq) return;
      byId("st-img-before").src = data.before_data_url;
      byId("st-img-after").src = data.after_data_url;
      byId("st-sbs-before").src = data.before_data_url;
      byId("st-sbs-after").src = data.after_data_url;
      if (Number.isFinite(data.duration_s) && data.duration_s > 0) {
        state.clipDuration = data.duration_s;
        byId("st-time").max = String(Math.max(0.1, data.duration_s - 0.05).toFixed(2));
        byId("st-time-label").textContent = `${state.t.toFixed(2)}s / ${state.clipDuration.toFixed(1)}s`;
      }
      byId("st-stats").textContent =
        `${data.width}x${data.height} · ${data.elapsed_ms} ms (${data.source}) · ` +
        `frames: ${data.frames} · OSD cells: ${data.osd_cells} · rainbow rows healed: ${data.rainbow_rows_healed} · ` +
        `digest: ${String(data.settings_digest || "").slice(0, 10)}`;
      msg.hidden = true;
    } catch (err) {
      if (seq !== state.previewSeq) return;
      msg.textContent = `Preview error: ${err.message}`;
      msg.hidden = false;
    }
  }

  async function renderClipPreview() {
    if (!state.recordingId || !state.working) return;
    const btn = byId("st-render-clip");
    const msg = byId("st-stage-msg");
    btn.disabled = true;
    setViewMode("clip");
    msg.textContent = "Rendering 5s preview clip...";
    msg.hidden = false;

    try {
      const res = await fetch("/api/v2/studio/preview-clip", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          recording: state.recordingId,
          start_s: state.t,
          duration_s: 5.0,
          profile: buildPayloadProfile(),
        }),
      });
      if (!res.ok) {
        const errData = await res.json().catch(() => ({}));
        throw new Error(errData.error || `${res.status} ${res.statusText}`);
      }
      const elapsed = res.headers.get("X-Preview-Elapsed-Ms") || "?";
      const enc = res.headers.get("X-Preview-Encoder") || "?";
      const frames = res.headers.get("X-Preview-Frames") || "?";
      const blob = await res.blob();
      if (state.clipBlobUrl) {
        URL.revokeObjectURL(state.clipBlobUrl);
      }
      state.clipBlobUrl = URL.createObjectURL(blob);
      const vid = byId("st-preview-video");
      vid.src = state.clipBlobUrl;
      vid.currentTime = 0;
      vid.play().catch(() => {});
      byId("st-stats").textContent = `5s clip preview · ${elapsed} ms (${enc}) · ${frames} frames`;
      msg.hidden = true;
    } catch (err) {
      msg.textContent = `Clip preview failed: ${err.message}`;
      msg.hidden = false;
    } finally {
      btn.disabled = false;
    }
  }

  function setViewMode(mode) {
    state.viewMode = mode;
    const wipe = byId("st-wipe");
    const sbs = byId("st-sbs");
    const clipWrap = byId("st-clip-wrap");
    wipe.hidden = mode === "sbs" || mode === "clip";
    sbs.hidden = mode !== "sbs";
    clipWrap.hidden = mode !== "clip";
    wipe.classList.toggle("mode-before", mode === "before");
    wipe.classList.toggle("mode-after", mode === "after");
    if (mode !== "clip") {
      byId("st-preview-video").pause();
    }
    for (const btn of document.querySelectorAll("[data-st-view]")) {
      btn.classList.toggle("active", btn.dataset.stView === mode);
    }
  }

  // Monotone Fritsch-Carlson cubic spline matching internal/grade/grade.go
  function evalSpline(pts, x) {
    const n = pts.length;
    if (n < 2) return x;
    if (x <= pts[0].x) return pts[0].y;
    if (x >= pts[n - 1].x) return pts[n - 1].y;
    const dx = [];
    const d = [];
    for (let i = 0; i < n - 1; i++) {
      const h = pts[i + 1].x - pts[i].x;
      dx.push(h);
      d.push(h > 0 ? (pts[i + 1].y - pts[i].y) / h : 0);
    }
    const m = new Array(n).fill(0);
    m[0] = d[0];
    m[n - 1] = d[n - 2];
    for (let i = 1; i < n - 1; i++) {
      if (d[i - 1] * d[i] <= 0) {
        m[i] = 0;
      } else {
        const w1 = 2 * dx[i] + dx[i - 1];
        const w2 = dx[i] + 2 * dx[i - 1];
        m[i] = (w1 + w2) / (w1 / d[i - 1] + w2 / d[i]);
      }
    }
    for (let i = 0; i < n - 1; i++) {
      if (Math.abs(d[i]) < 1e-12) {
        m[i] = 0;
        m[i + 1] = 0;
        continue;
      }
      const a = m[i] / d[i];
      const b = m[i + 1] / d[i];
      const r2 = a * a + b * b;
      if (r2 > 9) {
        const tau = 3 / Math.sqrt(r2);
        m[i] = tau * a * d[i];
        m[i + 1] = tau * b * d[i];
      }
    }
    let lo = 0;
    let hi = n - 1;
    while (lo + 1 < hi) {
      const mid = (lo + hi) >> 1;
      if (pts[mid].x <= x) lo = mid;
      else hi = mid;
    }
    const h = pts[lo + 1].x - pts[lo].x;
    const t = (x - pts[lo].x) / h;
    const t2 = t * t;
    const t3 = t2 * t;
    const v =
      (2 * t3 - 3 * t2 + 1) * pts[lo].y +
      (t3 - 2 * t2 + t) * h * m[lo] +
      (-2 * t3 + 3 * t2) * pts[lo + 1].y +
      (t3 - t2) * h * m[lo + 1];
    return Math.max(0, Math.min(1, v));
  }

  function evalSimpleTone(g, x) {
    const gamma = g.gamma > 0 ? g.gamma : 1.0;
    const contrast = g.contrast > 0 ? g.contrast : 1.0;
    const brightness = g.brightness || 0.0;
    let v = gamma !== 1.0 ? x ** (1.0 / gamma) : x;
    v = (v - 0.5) * contrast + 0.5 + brightness;
    return Math.max(0, Math.min(1, v));
  }

  function drawToneCurve() {
    const cv = byId("st-curve");
    if (!cv || !state.working) return;
    const dpr = window.devicePixelRatio || 1;
    const rect = cv.getBoundingClientRect();
    const w = Math.max(220, Math.floor(rect.width || 320));
    const h = Math.max(120, Math.floor(rect.height || 150));
    if (cv.width !== Math.floor(w * dpr) || cv.height !== Math.floor(h * dpr)) {
      cv.width = Math.floor(w * dpr);
      cv.height = Math.floor(h * dpr);
    }
    const ctx = cv.getContext("2d");
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    const pad = 10;
    const pw = w - pad * 2;
    const ph = h - pad * 2;

    ctx.clearRect(0, 0, w, h);
    ctx.strokeStyle = "#242c34";
    ctx.lineWidth = 1;
    for (let i = 0; i <= 4; i++) {
      const gx = pad + (pw * i) / 4;
      const gy = pad + (ph * i) / 4;
      ctx.beginPath();
      ctx.moveTo(gx, pad);
      ctx.lineTo(gx, pad + ph);
      ctx.stroke();
      ctx.beginPath();
      ctx.moveTo(pad, gy);
      ctx.lineTo(pad + pw, gy);
      ctx.stroke();
    }

    // Identity diagonal
    ctx.strokeStyle = "#414c57";
    ctx.setLineDash([4, 4]);
    ctx.beginPath();
    ctx.moveTo(pad, pad + ph);
    ctx.lineTo(pad + pw, pad);
    ctx.stroke();
    ctx.setLineDash([]);

    // Active LUT curve
    const pts = state.working.grade.points;
    const useSpline = state.curveMode === "spline" && pts.length >= 2;
    ctx.strokeStyle = "#5fb3ff";
    ctx.lineWidth = 2;
    ctx.beginPath();
    for (let i = 0; i <= 128; i++) {
      const x = i / 128;
      const y = useSpline ? evalSpline(pts, x) : evalSimpleTone(state.working.grade, x);
      const px = pad + x * pw;
      const py = pad + (1 - y) * ph;
      if (i === 0) ctx.moveTo(px, py);
      else ctx.lineTo(px, py);
    }
    ctx.stroke();

    if (useSpline) {
      for (let i = 0; i < pts.length; i++) {
        const px = pad + pts[i].x * pw;
        const py = pad + (1 - pts[i].y) * ph;
        ctx.fillStyle = i === state.dragPointIdx ? "#ffe066" : "#5fb3ff";
        ctx.beginPath();
        ctx.arc(px, py, 5, 0, Math.PI * 2);
        ctx.fill();
        ctx.strokeStyle = "#0c1218";
        ctx.lineWidth = 1.5;
        ctx.stroke();
      }
    }
  }

  function bindCurveCanvas() {
    const cv = byId("st-curve");
    const pad = 10;
    const toNorm = (e) => {
      const r = cv.getBoundingClientRect();
      const x = Math.max(0, Math.min(1, (e.clientX - r.left - pad) / Math.max(1, r.width - pad * 2)));
      const y = Math.max(0, Math.min(1, 1 - (e.clientY - r.top - pad) / Math.max(1, r.height - pad * 2)));
      return { x, y };
    };

    cv.addEventListener("pointerdown", (e) => {
      if (state.curveMode !== "spline" || !state.working) return;
      const pts = state.working.grade.points;
      if (pts.length < 2) return;
      const pos = toNorm(e);
      let best = -1;
      let bestDist = 0.08;
      for (let i = 0; i < pts.length; i++) {
        const dist = Math.hypot(pts[i].x - pos.x, pts[i].y - pos.y);
        if (dist < bestDist) {
          bestDist = dist;
          best = i;
        }
      }
      if (best === -1) return;
      state.dragPointIdx = best;
      cv.setPointerCapture(e.pointerId);
      drawToneCurve();
    });

    cv.addEventListener("pointermove", (e) => {
      if (state.dragPointIdx < 0 || !state.working) return;
      const pts = state.working.grade.points;
      const i = state.dragPointIdx;
      const pos = toNorm(e);
      pts[i].y = Math.round(pos.y * 100) / 100;
      if (i > 0 && i < pts.length - 1) {
        const minX = pts[i - 1].x + 0.03;
        const maxX = pts[i + 1].x - 0.03;
        pts[i].x = Math.round(Math.max(minX, Math.min(maxX, pos.x)) * 100) / 100;
      }
      markDirty();
    });

    const release = () => {
      if (state.dragPointIdx >= 0) {
        state.dragPointIdx = -1;
        drawToneCurve();
      }
    };
    cv.addEventListener("pointerup", release);
    cv.addEventListener("pointercancel", release);
  }

  async function saveProfile(asNew) {
    if (!state.working) return;
    const prof = buildPayloadProfile();
    if (asNew) {
      const id = byId("st-save-id").value.trim().toLowerCase();
      const label = byId("st-save-label").value.trim();
      const desc = byId("st-save-desc").value.trim();
      if (!id) {
        showToast("Enter a profile ID (e.g. dawn-warm)");
        return;
      }
      prof.id = id;
      prof.label = label || id;
      prof.description = desc;
      prof.grade.id = id;
      prof.grade.label = prof.label;
      prof.grade.description = desc;
    }
    try {
      const saved = await apiJSON("/api/v2/profiles", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(prof),
      });
      state.selectedProfileId = saved.id;
      state.dirty = false;
      byId("st-save-as-box").hidden = true;
      await loadProfiles();
      loadProfileIntoEditor(saved.id, false);
      showToast(`Saved profile "${saved.id}"`);
    } catch (err) {
      showToast(`Save failed: ${err.message}`);
    }
  }

  async function deleteSelectedProfile() {
    const id = state.selectedProfileId;
    if (!id) return;
    try {
      await apiJSON(`/api/v2/profiles/${encodeURIComponent(id)}`, { method: "DELETE" });
      state.dirty = false;
      state.selectedProfileId = "natural";
      await loadProfiles();
      loadProfileIntoEditor(state.selectedProfileId, true);
      showToast(`Deleted profile "${id}"`);
    } catch (err) {
      showToast(`Delete failed: ${err.message}`);
    }
  }

  // Queue / Ductile
  async function refreshQueueStatus() {
    try {
      const data = await apiJSON("/api/v2/queue/status");
      renderQueue(data);
    } catch (err) {
      renderQueue({ configured: true, available: false, error: err.message, jobs: [], logs: [] });
    }
  }

  function renderQueue(data) {
    const badge = byId("st-queue-badge");
    const disableActions = !data.configured || !data.available;
    byId("st-queue-clip").disabled = disableActions;
    byId("st-queue-session").disabled = disableActions;
    byId("st-queue-hash").disabled = disableActions;

    if (!data.configured) {
      badge.className = "badge muted";
      badge.textContent = "Queue not configured";
    } else if (!data.available) {
      badge.className = "badge err";
      badge.textContent = `Queue offline: ${data.error || "unreachable"}`;
    } else {
      const depth = data.health?.queue_depth ?? 0;
      const ver = data.health?.version || "";
      badge.className = "badge ok";
      badge.textContent = `Ductile ${ver} ready · depth ${depth}`.trim();
    }

    const tbody = byId("st-queue-body");
    tbody.innerHTML = "";
    const rows = [];
    const seen = new Set();

    for (const j of data.jobs || []) {
      seen.add(j.job_id);
      rows.push({
        job_id: j.job_id,
        command: `${j.plugin}/${j.command}`,
        status: j.status,
        at: j.started_at || j.created_at || "",
        detail: "",
      });
    }
    for (const l of data.logs || []) {
      const detail = formatLogDetail(l);
      const existing = rows.find((r) => r.job_id === l.job_id);
      if (existing) {
        existing.status = l.status || existing.status;
        existing.detail = detail;
      } else if (!seen.has(l.job_id)) {
        seen.add(l.job_id);
        rows.push({
          job_id: l.job_id,
          command: `${l.plugin}/${l.command}`,
          status: l.status,
          at: l.completed_at || l.created_at || "",
          detail,
        });
      }
    }

    if (rows.length === 0) {
      const tr = document.createElement("tr");
      const td = document.createElement("td");
      td.colSpan = 5;
      td.className = "muted";
      td.textContent = data.configured ? "No queued or completed jobs yet." : "Configure queue_url to enable Ductile queuing.";
      tr.append(td);
      tbody.append(tr);
      return;
    }

    for (const r of rows.slice(0, 30)) {
      const tr = document.createElement("tr");
      const tdId = document.createElement("td");
      tdId.className = "mono";
      tdId.textContent = String(r.job_id || "").slice(0, 8);
      const tdCmd = document.createElement("td");
      tdCmd.className = "mono";
      tdCmd.textContent = r.command;
      const tdSt = document.createElement("td");
      const sp = document.createElement("span");
      sp.className = `badge ${r.status || "muted"}`;
      sp.textContent = r.status || "unknown";
      tdSt.append(sp);
      const tdAt = document.createElement("td");
      tdAt.className = "mono muted";
      tdAt.textContent = r.at ? r.at.replace("T", " ").slice(0, 19) : "";
      const tdDet = document.createElement("td");
      tdDet.className = "result-col";
      tdDet.textContent = r.detail;
      tr.append(tdId, tdCmd, tdSt, tdAt, tdDet);
      tbody.append(tr);
    }
  }

  function formatLogDetail(l) {
    if (l.last_error) return l.last_error;
    if (l.result && typeof l.result === "object") {
      if (l.result.error) return l.result.error;
      if (l.result.result) return l.result.result;
    }
    if (typeof l.result === "string") return l.result;
    return "";
  }

  function connectQueueStream() {
    closeQueueStream();
    try {
      const es = new EventSource("/api/v2/queue/events");
      state.queueSource = es;
      const onUpdate = (ev) => {
        void refreshQueueStatus();
        if (ev?.type === "job.completed") {
          window.wbExplorer?.refreshVersions?.();
          if (state.sessionId) {
            void selectSession(state.sessionId, state.recordingId, state.t);
          }
        }
      };
      es.addEventListener("job.enqueued", onUpdate);
      es.addEventListener("job.started", onUpdate);
      es.addEventListener("job.completed", onUpdate);
      es.addEventListener("job.failed", onUpdate);
      es.onerror = () => {
        // EventSource reconnects automatically; fallback poll keeps UI fresh.
      };
    } catch {
      // Fallback polling handles environments without EventSource.
    }
    state.queuePollTimer = window.setInterval(() => {
      if (state.active) {
        void refreshQueueStatus();
      }
    }, 8000);
  }

  function closeQueueStream() {
    if (state.queueSource) {
      state.queueSource.close();
      state.queueSource = null;
    }
    if (state.queuePollTimer) {
      window.clearInterval(state.queuePollTimer);
      state.queuePollTimer = null;
    }
  }

  async function enqueueClean(wholeSession) {
    if (!state.sessionId) return;
    if (state.dirty) {
      showToast("Save your modified profile first (Save / Save As) so the queue renders the exact settings.");
      return;
    }
    let profiles = [state.selectedProfileId];
    if (wholeSession) {
      const checked = Array.from(byId("st-batch-profiles").querySelectorAll("input:checked")).map((el) => el.value);
      if (checked.length > 0) {
        profiles = checked;
      }
    }
    const sessionName = state.sessionId.replace(/^session:/, "");
    const body = {
      session: sessionName,
      profiles,
    };
    if (!wholeSession && state.recordingId) {
      body.clip = state.recordingId;
    }
    try {
      const data = await apiJSON("/api/v2/queue/clean", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const count = Array.isArray(data.enqueued) ? data.enqueued.length : 1;
      showToast(`Queued ${count} clean job${count === 1 ? "" : "s"} in Ductile`);
      await refreshQueueStatus();
    } catch (err) {
      showToast(`Queue clean failed: ${err.message}`);
    }
  }

  async function enqueueHash() {
    if (!state.sessionId) return;
    const sessionName = state.sessionId.replace(/^session:/, "");
    const verify = byId("st-hash-verify").checked;
    try {
      await apiJSON("/api/v2/queue/hash", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ session: sessionName, verify }),
      });
      showToast(`Queued SHA-256 ${verify ? "verify" : "hash"} for ${sessionName}`);
      await refreshQueueStatus();
    } catch (err) {
      showToast(`Queue hash failed: ${err.message}`);
    }
  }

  function bindWipeSlider() {
    const wipe = byId("st-wipe");
    let dragging = false;
    const setFromClientX = (clientX) => {
      const r = wipe.getBoundingClientRect();
      const pct = Math.max(0, Math.min(100, ((clientX - r.left) / Math.max(1, r.width)) * 100));
      state.wipePct = pct;
      wipe.style.setProperty("--wipe", `${pct.toFixed(1)}%`);
    };
    wipe.addEventListener("pointerdown", (e) => {
      if (state.viewMode !== "wipe") return;
      dragging = true;
      wipe.setPointerCapture(e.pointerId);
      setFromClientX(e.clientX);
    });
    wipe.addEventListener("pointermove", (e) => {
      if (!dragging) return;
      setFromClientX(e.clientX);
    });
    const stop = () => {
      dragging = false;
    };
    wipe.addEventListener("pointerup", stop);
    wipe.addEventListener("pointercancel", stop);
  }

  function wireControls() {
    byId("tab-explorer").onclick = () => setTab("explorer");
    byId("tab-studio").onclick = () => setTab("studio");
    byId("open-studio").onclick = () => {
      const exp = window.wbExplorer?.getState?.();
      setTab("studio");
      if (exp?.sessionId) {
        void enterStudio(exp);
      }
    };

    byId("st-session").onchange = (e) => {
      void selectSession(e.target.value);
    };
    byId("st-clip").onchange = (e) => selectClip(e.target.value);
    byId("st-time").oninput = (e) => setTime(Number(e.target.value), false);
    byId("st-step-back-s").onclick = () => setTime(state.t - 1.0, true);
    byId("st-step-back-f").onclick = () => setTime(state.t - 1 / 60, true);
    byId("st-step-fwd-f").onclick = () => setTime(state.t + 1 / 60, true);
    byId("st-step-fwd-s").onclick = () => setTime(state.t + 1.0, true);
    byId("st-refresh-frame").onclick = () => {
      if (state.viewMode === "clip") setViewMode("wipe");
      void renderFramePreview();
    };
    byId("st-render-clip").onclick = () => {
      void renderClipPreview();
    };
    byId("st-auto-preview").onchange = (e) => {
      state.autoPreview = e.target.checked;
    };

    for (const btn of document.querySelectorAll("[data-st-view]")) {
      btn.onclick = () => setViewMode(btn.dataset.stView);
    }

    byId("st-profile").onchange = (e) => loadProfileIntoEditor(e.target.value, true);
    byId("st-reset").onclick = () => loadProfileIntoEditor(state.selectedProfileId, true);
    byId("st-save").onclick = () => {
      void saveProfile(false);
    };
    byId("st-save-as").onclick = () => {
      const box = byId("st-save-as-box");
      box.hidden = !box.hidden;
      if (!box.hidden && state.working) {
        byId("st-save-id").value = `${state.selectedProfileId}-custom`;
        byId("st-save-label").value = `${state.working.label} Custom`;
        byId("st-save-desc").value = state.working.description || "";
        byId("st-save-id").focus();
      }
    };
    byId("st-save-as-confirm").onclick = () => {
      void saveProfile(true);
    };
    byId("st-save-as-cancel").onclick = () => {
      byId("st-save-as-box").hidden = true;
    };
    byId("st-delete").onclick = () => {
      void deleteSelectedProfile();
    };

    byId("st-mode").onchange = (e) => {
      state.working.mode = e.target.value;
      markDirty();
    };
    byId("st-osd").onchange = (e) => {
      state.working.osd_restore = e.target.checked;
      markDirty();
    };

    const bindNum = (id, outId, applyFn, fmtFn) => {
      byId(id).oninput = (e) => {
        const v = Number(e.target.value);
        byId(outId).textContent = fmtFn(v);
        applyFn(v);
        markDirty();
      };
    };

    bindNum("st-grid", "st-grid-val", (v) => { state.working.grid = Math.round(v); }, (v) => String(Math.round(v)));
    bindNum("st-luma-lo", "st-luma-lo-val", (v) => {
      state.working.luma_lo = v;
      if (state.working.luma_hi <= v + 0.5) {
        state.working.luma_hi = v + 0.5;
        setSlider("st-luma-hi", "st-luma-hi-val", state.working.luma_hi, (x) => x.toFixed(1));
      }
    }, (v) => v.toFixed(1));
    bindNum("st-luma-hi", "st-luma-hi-val", (v) => {
      state.working.luma_hi = Math.max(v, state.working.luma_lo + 0.5);
    }, (v) => v.toFixed(1));
    bindNum("st-tilt", "st-tilt-val", (v) => { state.working.tilt_deg = v; }, (v) => `${v.toFixed(0)}°`);
    bindNum("st-focal", "st-focal-val", (v) => { state.working.focal_px = v; }, (v) => `${v.toFixed(0)}px`);

    bindNum("st-sat", "st-sat-val", (v) => { state.working.grade.saturation = v; }, (v) => v.toFixed(2));
    bindNum("st-warmth", "st-warmth-val", (v) => { state.working.grade.warmth = v; }, (v) => v.toFixed(1));
    bindNum("st-tint", "st-tint-val", (v) => { state.working.grade.tint = v; }, (v) => v.toFixed(1));
    bindNum("st-sharpen", "st-sharpen-val", (v) => { state.working.grade.sharpen = v; }, (v) => v.toFixed(2));

    bindNum("st-gamma", "st-gamma-val", (v) => { state.working.grade.gamma = v; }, (v) => v.toFixed(2));
    bindNum("st-contrast", "st-contrast-val", (v) => { state.working.grade.contrast = v; }, (v) => v.toFixed(2));
    bindNum("st-brightness", "st-brightness-val", (v) => { state.working.grade.brightness = v; }, (v) => v.toFixed(2));

    byId("st-curve-spline-btn").onclick = () => {
      state.curveMode = "spline";
      if (state.working.grade.points.length < 2) {
        state.working.grade.points = DEFAULT_POINTS.map((pt) => ({ ...pt }));
      }
      syncControlsFromWorking();
      markDirty();
    };
    byId("st-curve-simple-btn").onclick = () => {
      state.curveMode = "simple";
      syncControlsFromWorking();
      markDirty();
    };

    byId("st-queue-clip").onclick = () => {
      void enqueueClean(false);
    };
    byId("st-queue-session").onclick = () => {
      void enqueueClean(true);
    };
    byId("st-queue-hash").onclick = () => {
      void enqueueHash();
    };
    byId("st-queue-refresh").onclick = () => {
      void refreshQueueStatus();
    };

    bindWipeSlider();
    bindCurveCanvas();
    window.addEventListener("resize", () => {
      if (state.active) drawToneCurve();
    });
  }

  wireControls();
})();
