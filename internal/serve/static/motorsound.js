// Motor sound (rung 7.3): the trainer's four-motor sound engine, driven by the blackbox eRPM.
//
// Source: fpvtrainer, client/audio/rotor.ts at commit a7814c33e568a20ab364995d0313257302fbe087 (unchanged since 0.50.1, 20 Nov 2026).
// That repository is Matt's own and private; he asked for the engine to be folded in (22 Dec 2026), and this is that file
// translated by hand to plain JavaScript, with the comments and the tuned BASELINE kept. Taken from it: BASELINE, the quad-X layout,
// the per-motor wave, the voice graph (oscillator, tracking lowpass, idle whine, detune and drift, broadband noise pulsed at the
// blade-pass rate, compressor) and the per-frame update of that graph. Left behind: the flight model's inference of four motors from
// thrust and body accelerations (mixMotors, washFrom, the acceleration estimator), because the blackbox has the motors themselves, and
// the trainer's Size, Character and Motor split settings and saved sounds (paramsFor, baseFrom), which this page does not offer.
//
// The page's default voice is now the matched one below, measured from a recording; the trainer's stays as a choice.
// What is new here is drive(): the page hands in each motor's real shaft rate and level for the moment on the clock, and the voice
// plays them. The rest of the file is the pure lookup from a session time to a blackbox sample, and the controller that holds the
// AudioContext. The page's one clock is the only clock; nothing here keeps time of its own.
(() => {
  /* Matt tuned these 26 values by ear. fsMax is the shaft rate at full throttle, which here is used only where a log has no eRPM. */
  const BASELINE = Object.freeze({ fsMax: 720, blades: 3, lag: 0.012, decay: 3.5, imb: -36, side: -35, elec: 4.5, bright: 1,
    whine: -46, cog: 62, bb: -14, bbCenter: 4, am: 0.5, loud: 2.2, motorVol: -9, jitter: 6, drift: 12, detune: 1, alphaFull: 530,
    yawFull: 250, yawHold: 0.025, idle: 0.05, width: 0.3, washDepth: 55, washDiff: 0.18, vol: -6 });
  const WAVE_KEYS = ["blades", "decay", "imb", "side", "elec"];

  const dB = (x) => 10 ** (x / 20);
  const clamp01 = (v) => Math.max(0, Math.min(1, v));

  /* A Betaflight quad-X from above, in the blackbox's motor order (motor 0 is rear right). x: +1 right; y: +1 front; d: +1 for the
     diagonal whose speed-up yaws right. */
  const LAYOUT = Object.freeze([
    { name: "RR", x: 1, y: -1, d: 1 }, { name: "FR", x: 1, y: 1, d: -1 }, { name: "RL", x: -1, y: -1, d: -1 }, { name: "FL", x: -1, y: 1, d: 1 }]);

  // ---------------------------------------------------------------- pure: eRPM and the sample at a time
  const MOTOR_TOP = 2047;  // the motor command at full, as the page's motor chart reads it
  const MAX_HZ = 1500;     // the engine's own top for a shaft rate (RANGES.fsMax); a reading above it is a telemetry glitch
  const BIN = 0.04;        // /api/bb gives one value per 40 ms bin, stamped at the bin's start
  const HOLD = 0.5;        // a motor with no eRPM reading keeps its last one for up to this long
  const GAP = 0.25;        // a step of more than this in the session clock is a seek, not playing on

  /* A shaft rate in Hz from a reading in hundreds of eRPM and the motor's pole count: eRPM counts electrical turns, and a motor of
     N poles turns the shaft once for each N/2 of them. Null for anything that is not a reading (null, 0, not a number), a pole
     count that is not an even number of 2 or more, or a rate the engine could not play. */
  function shaftHz(e100, poles) {
    if (!Number.isFinite(e100) || e100 <= 0) return null;
    if (!Number.isInteger(poles) || poles < 2 || poles % 2 !== 0) return null;
    const hz = (e100 * 100) / 60 / (poles / 2);
    return hz > 0 && hz <= MAX_HZ ? hz : null;
  }

  /* The index of the 40 ms bin holding t in ts (sorted), or -1 when t is before the first, past the last bin, or in a gap: so
     outside an arm there is no sample, and the next arm's first bin does not play early. This is the stick overlay's rule. */
  function binAt(ts, t) {
    if (!ts || !ts.length || !Number.isFinite(t)) return -1;
    let lo = 0;
    let hi = ts.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (ts[mid] < t) lo = mid + 1;
      else hi = mid;
    }
    const i = lo === ts.length || ts[lo] > t ? lo - 1 : lo;
    return i < 0 || t - ts[i] >= BIN ? -1 : i;
  }

  /* Which source plays each arm. An arm (a run of bins with a motor command, set off from the next by a null row) plays from eRPM
     when at least half its bins have a usable reading for all four motors, and from the motor command for the whole arm otherwise,
     so a sparse log does not flip between two models that disagree by up to 60 percent. The pack's source, for the note, is
     "erpm" (every arm from eRPM), "mixed" (some), "sparse" (readings, but too few in every arm), "nopoles" (readings and no usable
     pole count), "command" (no eRPM in the log at all) or "none" (no blackbox). */
  const planCache = new WeakMap();
  function plan(bb) {
    if (!bb?.t?.length || !bb.m0) return null;
    if (planCache.has(bb)) return planCache.get(bb);
    const n = bb.t.length;
    const ok = new Uint8Array(n);
    const reading = (k, i) => Number.isFinite(bb[`e${k}`]?.[i]) && bb[`e${k}`][i] > 0;
    let readings = false;
    let arms = 0;
    let good = 0;
    let first = -1;
    for (let i = 0; i <= n; i++) {
      const inArm = i < n && Number.isFinite(bb.m0[i]);
      if (inArm && first < 0) first = i;
      if (!inArm && first >= 0) {
        let all = 0;
        for (let j = first; j < i; j++) if ([0, 1, 2, 3].every((k) => shaftHz(bb[`e${k}`]?.[j], bb.poles) !== null)) all++;
        arms++;
        if (all * 2 >= i - first) { good++; ok.fill(1, first, i); }
        first = -1;
      }
      if (i < n && !readings) readings = [0, 1, 2, 3].some((k) => reading(k, i));
    }
    const source = !readings ? "command" : shaftHz(1, bb.poles) === null ? "nopoles" : good === arms ? "erpm" : good ? "mixed" : "sparse";
    const out = { ok, source };
    planCache.set(bb, out);
    return out;
  }
  const motorSource = (bb) => plan(bb)?.source ?? "none";

  /* The shaft rate of motor k at bin i: its reading, or the last one in the 0.5 s before it inside the same arm. */
  function holdHz(bb, k, i) {
    for (let j = i; j >= 0 && bb.t[i] - bb.t[j] <= HOLD && Number.isFinite(bb.m0[j]); j--) {
      const h = shaftHz(bb[`e${k}`]?.[j], bb.poles);
      if (h !== null) return h;
    }
    return null;
  }

  /* The four motors at session time t. hz is each shaft rate from the eRPM, or null where there is none to use. rpmT is the
     rotation as a fraction of full, which is what the engine's loudness, brightness and whine are tuned on: with a rate it is
     the shaft rate over BASELINE.fsMax (720 Hz, close to the top of the quad's own logs, 650 to 750 Hz); without one it is the
     engine's own, the square root of the motor command, and the voice takes the engine's rate for it. A motor's last reading is
     held for up to 0.5 s, and an arm with sparse eRPM plays from the command throughout. Null when t is not inside an arm, or
     the motor command is missing: silence. */
  function motorFrame(bb, t) {
    const i = binAt(bb?.t, t);
    if (i < 0) return null;
    const useERPM = plan(bb).ok[i] === 1;
    const rpmT = [];
    const hz = [];
    for (let k = 0; k < 4; k++) {
      const m = bb[`m${k}`]?.[i];
      if (!Number.isFinite(m)) return null;
      const h = useERPM ? holdHz(bb, k, i) : null;
      hz.push(h);
      rpmT.push(h === null ? Math.sqrt(clamp01(m / MOTOR_TOP)) : clamp01(h / BASELINE.fsMax));
    }
    return { rpmT, hz };
  }

  // ---------------------------------------------------------------- the voice
  /* The voice: builds its nodes on ac and plays into out. rand is the randomness for each motor's character and the noise. */
  function createVoice(ac, out, initial, rand = Math.random) {
    let p = { ...initial };
    let gain = 1;
    const motors = LAYOUT.map((m) => ({ ...m, imbOff: (rand() * 2 - 1) * 4, det: rand() * 2 - 1,
      phases: Array.from({ length: 49 }, () => rand() * Math.PI * 2) }));
    function smoothNoise(sec, pts) {
      const sr = ac.sampleRate;
      const n = Math.floor(sr * sec);
      const b = ac.createBuffer(1, n, sr);
      const d = b.getChannelData(0);
      const k = Math.max(2, Math.round(sec * pts));
      const v = [];
      for (let i = 0; i < k; i++) v.push(rand() * 2 - 1);
      v.push(v[0]);
      let ss = 0;
      for (let i = 0; i < n; i++) {
        const q = (i / n) * k;
        const j = Math.floor(q);
        const u = (1 - Math.cos((q - j) * Math.PI)) / 2;
        const y = v[j] * (1 - u) + v[j + 1] * u;
        d[i] = y;
        ss += y * y;
      }
      const r = Math.sqrt(ss / n) || 1;
      for (let i = 0; i < n; i++) d[i] /= r;
      return b;
    }
    function whiteNoise(sec) {
      const sr = ac.sampleRate;
      const b = ac.createBuffer(1, Math.floor(sr * sec), sr);
      const d = b.getChannelData(0);
      for (let i = 0; i < d.length; i++) d[i] = rand() * 2 - 1;
      return b;
    }
    const sources = [];
    function loop(buf, rate) {
      const s = ac.createBufferSource();
      s.buffer = buf;
      s.loop = true;
      s.playbackRate.value = rate;
      s.start(0, rand() * buf.duration);
      sources.push(s);
      return s;
    }
    /* One wave per motor: the fundamental is the shaft rate, so harmonic h is h times it; every blades-th harmonic is a blade-pass one. */
    function motorWave(m) {
      const N = 48;
      const B = p.blades;
      const re = new Float32Array(N + 1);
      const im = new Float32Array(N + 1);
      for (let h = 1; h <= N; h++) {
        let L;
        if (h % B === 0) {
          const k = h / B;
          L = -p.decay * (k - 1);
          if (k === 2) L += p.elec;
        } else if (h < B) L = p.imb + m.imbOff - (h - 1) * 6;
        else L = p.side + m.imbOff * 0.5 - p.decay * Math.floor(h / B) * 0.7;
        const a = dB(L);
        re[h] = a * Math.cos(m.phases[h]);
        im[h] = a * Math.sin(m.phases[h]);
      }
      return ac.createPeriodicWave(re, im, { disableNormalization: true });
    }

    const master = ac.createGain();
    master.gain.value = 0;
    const comp = ac.createDynamicsCompressor();
    comp.threshold.value = -10;
    comp.ratio.value = 4;
    master.connect(comp);
    comp.connect(out);
    const fastB = smoothNoise(8, 40);
    const slowB = smoothNoise(16, 2);
    const white = whiteNoise(2);
    const nodes = motors.map((m) => {
      const osc = ac.createOscillator();
      osc.setPeriodicWave(motorWave(m));
      osc.frequency.value = 300;
      const lp = ac.createBiquadFilter();
      lp.type = "lowpass";
      lp.Q.value = 0.5;
      lp.frequency.value = 4000;
      const g = ac.createGain();
      g.gain.value = 0;
      const pan = ac.createStereoPanner();
      pan.pan.value = m.x * p.width;
      const wh = ac.createOscillator();
      wh.type = "triangle";
      wh.frequency.value = 6000;
      const whg = ac.createGain();
      whg.gain.value = 0;
      osc.connect(lp);
      lp.connect(g);
      g.connect(pan);
      pan.connect(master);
      wh.connect(whg);
      whg.connect(pan);
      // per-motor variation at audio rate, into the oscillators' detune (cents)
      const fast = loop(fastB, 0.9 + 0.2 * rand());
      const slow = loop(slowB, 0.8 + 0.4 * rand());
      const fg = ac.createGain();
      const sg = ac.createGain();
      fast.connect(fg);
      slow.connect(sg);
      fg.connect(osc.detune);
      sg.connect(osc.detune);
      fg.connect(wh.detune);
      sg.connect(wh.detune);
      osc.start();
      wh.start();
      sources.push(osc, wh);
      return { osc, lp, g, pan, wh, whg, fg, sg };
    });
    // broadband: band-passed noise, pulsed at the mean blade-pass rate
    const nz = loop(white, 1);
    const bp = ac.createBiquadFilter();
    bp.type = "bandpass";
    bp.Q.value = 0.8;
    const amG = ac.createGain();
    const amOsc = ac.createOscillator();
    const amD = ac.createGain();
    const bbG = ac.createGain();
    bbG.gain.value = 0;
    amOsc.frequency.value = 900;
    amOsc.connect(amD);
    amD.connect(amG.gain);
    amOsc.start();
    sources.push(amOsc);
    nz.connect(bp);
    bp.connect(amG);
    amG.connect(bbG);
    bbG.connect(master);

    function setParams(next) {
      const rebuild = WAVE_KEYS.some((k) => next[k] !== p[k]);
      p = { ...next };
      if (rebuild) for (const [i, m] of motors.entries()) nodes[i].osc.setPeriodicWave(motorWave(m));
    }
    /* The output gain for a volume setting: 1 at 0.5, linear, 0 for 0 or anything that is not a positive number. */
    function setVolume(v) { gain = typeof v === "number" && Number.isFinite(v) && v > 0 ? v / 0.5 : 0; }

    /* One frame of the motors. f is null for silence, or {rpmT: four fractions of full rotation, hz: four shaft rates or null}. A null
       rate is the engine's own, fsMax times rpmT. On a jump (a seek) the two oscillator pitches land at once, which makes no
       click because the level is not at once, and every gain and filter moves over 3 ms; otherwise each moves toward its
       target over the motor lag, as the engine does. No oscillator is driven below 1 Hz. Prop wash is off: it was a guess from the flight model and
       the blackbox does not carry one. */
    function drive(f, jump = false) {
      const t = ac.currentTime;
      if (!f || gain <= 0) {
        master.gain.setTargetAtTime(0, t, 0.05);
        return;
      }
      const aim = (param, v, tau) => param.setTargetAtTime(v, t, jump ? Math.min(tau, 0.003) : tau);
      const pitch = (param, v, tau) => {
        if (jump) {
          param.cancelScheduledValues(t);
          param.setValueAtTime(v, t);
        } else param.setTargetAtTime(v, t, tau);
      };
      let sum = 0;
      let hzSum = 0;
      motors.forEach((M, i) => {
        const v = nodes[i];
        const rpmT = f.rpmT[i];
        const hz = Math.max(1, f.hz?.[i] ?? p.fsMax * rpmT);
        const fs = hz * (1 + (M.det * p.detune) / 100);
        const bpf = p.blades * fs;
        sum += rpmT;
        hzSum += hz;
        pitch(v.osc.frequency, fs, p.lag);
        aim(v.lp.frequency, Math.max(20, Math.min(18000, bpf * (2 + 6 * rpmT) * p.bright)), p.lag);
        aim(v.g.gain, dB(p.motorVol) * 0.25 * rpmT ** p.loud, p.lag);
        const wf = p.cog * fs;
        pitch(v.wh.frequency, Math.min(wf, 20000), p.lag);
        // The idle whine is a tone far above hearing at speed (the cogging order times the shaft rate). At low rpm it would fall
        // into the audible range as a squeal that is no part of the motor, so it is played only above 8 kHz.
        aim(v.whg.gain, wf < 8000 || wf > 17000 ? 0 : dB(p.whine) * (1 - rpmT) ** 2, p.lag);
        aim(v.fg.gain, p.jitter, 0.03);
        aim(v.sg.gain, p.drift, 0.1);
        aim(v.pan.pan, M.x * p.width, 0.05);
      });
      const mr = sum / 4;
      const mbpf = p.blades * (hzSum / 4);
      aim(bp.frequency, Math.max(20, Math.min(16000, mbpf * p.bbCenter)), 0.03);
      pitch(amOsc.frequency, Math.max(1, mbpf), 0.03);
      aim(amG.gain, 1 - p.am, 0.05);
      aim(amD.gain, p.am, 0.05);
      aim(bbG.gain, dB(p.bb) * mr ** 2.5, 0.03);
      // The master level is never set at once, so a jump does not click.
      master.gain.setTargetAtTime(dB(p.vol) * gain, t, jump ? 0.01 : 0.05);
    }
    function stop() {
      for (const s of sources) s.stop();
      comp.disconnect();
    }
    return { drive, setParams, setVolume, stop };
  }

  // ---------------------------------------------------------------- the matched voice
  /* A voice tuned to a measurement, not by ear: the 12 Dec 2026 Zoom recording of this quad, read against its own eRPM
     (card 7.3). What stands out of the recorder's background is mostly hiss. Tones show only at 1, 2, 3, 4 and 6 times the shaft
     rate, a few percent of the power, stronger as the motors speed up, and the hiss hardly pulses with the blades.
     hiss: [Hz, dB] in third octaves. toneHz and tones: at each of three shaft rates, each multiple's share of the power in dB.
     "matched" corrects the first take, "matched1", whose 3 to 6 kHz came largely from birds. */
  const TONES = Object.freeze({"1": [-25.7, -25.2, -23.7], "2": [-31.4, -27.7, -24.0], "3": [-27.2, -19.8, -17.2], "4": [-25.3, -24.9, -25.9], "6": [-27.1, -25.6, -20.6]});
  const TONE_HZ = Object.freeze([264, 352, 467]);
  const HISS = Object.freeze({
    matched: [[250, -32], [315, -24.5], [397, -25.5], [500, -27], [630, -20], [794, -22], [1000, -19], [1260, -16], [1587, -15], [2000, -11], [2520, -11], [3175, -11.5], [4000, -11.5], [5040, -11.5], [6350, -11.5], [8000, -12], [10079, -11], [12699, -14], [16000, -22]],
    matched1: [[250, -38.9], [315, -31.5], [397, -32.5], [500, -34.0], [630, -30.0], [794, -33.7], [1000, -26.3], [1260, -23.2], [1587, -21.4], [2000, -17.6], [2520, -11.8], [3175, -7.2], [4000, -5.0], [5040, -5.7], [6350, -10.2], [8000, -19.0], [10079, -19.9], [12699, -24.6], [16000, -33.8]],
  });
  const MATCH_GAIN = 0.05; // about as loud at hover as the trainer's voice
  const HISS_SHARE = 0.98;

  /* The amplitude of one motor's tone at multiple h and shaft rate hz, where one motor's whole power is a quarter of 1. */
  function toneAmp(h, hz) {
    const at = TONE_HZ;
    let i = 0;
    while (i < at.length - 2 && hz > at[i + 1]) i++;
    const u = clamp01((hz - at[i]) / (at[i + 1] - at[i]));
    const db = TONES[h][i] * (1 - u) + TONES[h][i + 1] * u;
    return Math.sqrt((2 * 10 ** (db / 10)) / 4);
  }

  /* An in-place inverse FFT without the 1/n: n is a power of two. */
  function ifft(re, im) {
    const n = re.length;
    for (let i = 1, j = 0; i < n; i++) {
      let bit = n >> 1;
      for (; j & bit; bit >>= 1) j ^= bit;
      j |= bit;
      if (i < j) { [re[i], re[j]] = [re[j], re[i]]; [im[i], im[j]] = [im[j], im[i]]; }
    }
    for (let len = 2; len <= n; len <<= 1) {
      const wr = Math.cos((2 * Math.PI) / len);
      const wi = Math.sin((2 * Math.PI) / len);
      for (let i = 0; i < n; i += len) {
        let cr = 1;
        let ci = 0;
        for (let k = i; k < i + len / 2; k++) {
          const m = k + len / 2;
          const xr = re[m] * cr - im[m] * ci;
          const xi = re[m] * ci + im[m] * cr;
          re[m] = re[k] - xr;
          im[m] = im[k] - xi;
          re[k] += xr;
          im[k] += xi;
          [cr, ci] = [cr * wr - ci * wi, cr * wi + ci * wr];
        }
      }
    }
  }

  /* Noise with the given third-octave shape and an rms of 1: a spectrum of that shape with random phases, turned back into
     samples, so it loops with no seam. */
  function shapedNoise(shape, sr, n, rand) {
    const points = shape.map(([f, db]) => [Math.log(f), db - 10 * Math.log10(f)]); // a band's level per Hz
    const re = new Float64Array(n);
    const im = new Float64Array(n);
    let j = 0;
    for (let k = 1; k < n / 2; k++) {
      const f = (k * sr) / n;
      if (f < 150) continue;
      const x = Math.log(f);
      while (j < points.length - 2 && x > points[j + 1][0]) j++;
      const [[x0, y0], [x1, y1]] = [points[j], points[j + 1]];
      const u = clamp01((x - x0) / (x1 - x0));
      const a = 10 ** ((y0 * (1 - u) + y1 * u) / 20) * Math.min(1, (18000 / f) ** 6);
      const ph = rand() * 2 * Math.PI;
      re[k] = a * Math.cos(ph);
      im[k] = a * Math.sin(ph);
      re[n - k] = re[k];
      im[n - k] = -im[k];
    }
    ifft(re, im);
    let ss = 0;
    for (let i = 0; i < n; i++) ss += re[i] * re[i];
    const r = Math.sqrt(ss / n) || 1;
    return Float32Array.from(re, (v) => v / r);
  }

  /* Making the noise takes some tens of milliseconds, so each shape is made once for a sample rate. */
  const noiseCache = new Map();
  function cachedNoise(shape, sr, n, rand) {
    const key = `${sr} ${n} ${JSON.stringify(shape)}`;
    if (!noiseCache.has(key)) noiseCache.set(key, shapedNoise(shape, sr, n, rand));
    return noiseCache.get(key);
  }

  /* The same drive, setVolume and stop as createVoice. */
  function createMatchedVoice(ac, out, shape, rand = Math.random) {
    let gain = 1;
    const sources = [];
    const n = 1 << 18;
    const noise = ac.createBuffer(1, n, ac.sampleRate);
    noise.getChannelData(0).set(cachedNoise(shape, ac.sampleRate, n, rand));
    // a slow wander of each motor's pitch, about 10 cents
    const wander = ac.createBuffer(1, Math.floor(ac.sampleRate * 8), ac.sampleRate);
    const w = wander.getChannelData(0);
    const points = Array.from({ length: 241 }, () => rand() * 2 - 1);
    points[240] = points[0];
    for (let i = 0; i < w.length; i++) {
      const q = (i / w.length) * 240;
      const j = Math.floor(q);
      w[i] = points[j] + (points[j + 1] - points[j]) * (q - j);
    }
    const node = (make, set = () => {}) => {
      const x = make.call(ac);
      set(x);
      return x;
    };
    const gainOf = (v) => node(ac.createGain, (g) => { g.gain.value = v; });
    const loop = (buf, rate = 1) => node(ac.createBufferSource, (s) => {
      s.buffer = buf;
      s.loop = true;
      s.playbackRate.value = rate;
      s.start(0, rand() * buf.duration);
      sources.push(s);
    });
    const master = gainOf(0);
    const comp = ac.createDynamicsCompressor();
    comp.threshold.value = -10;
    comp.ratio.value = 4;
    master.connect(comp);
    comp.connect(out);
    const motors = LAYOUT.map((m) => {
      const level = gainOf(0);
      const pan = node(ac.createStereoPanner, (p) => { p.pan.value = m.x * BASELINE.width; });
      level.connect(pan);
      pan.connect(master);
      const cents = gainOf(10);
      loop(wander, 0.8 + 0.4 * rand()).connect(cents);
      const osc = () => node(ac.createOscillator, (o) => {
        o.frequency.value = 300;
        cents.connect(o.detune);
        o.start(ac.currentTime + rand() * 0.01);
        sources.push(o);
      });
      // the hiss, pulsed a little once a turn
      const hiss = gainOf(Math.sqrt(HISS_SHARE / 4));
      const am = gainOf(1);
      loop(noise).connect(hiss);
      hiss.connect(am);
      am.connect(level);
      const turn = osc();
      const depth = gainOf(0.07);
      turn.connect(depth);
      depth.connect(am.gain);
      const tones = Object.keys(TONES).map(Number).map((h) => {
        const o = osc();
        const g = gainOf(0);
        o.connect(g);
        g.connect(level);
        return { h, o, g };
      });
      return { level, turn, tones };
    });

    function setVolume(v) { gain = typeof v === "number" && Number.isFinite(v) && v > 0 ? v / 0.5 : 0; }
    function drive(f, jump = false) {
      const t = ac.currentTime;
      if (!f || gain <= 0) {
        master.gain.setTargetAtTime(0, t, 0.05);
        return;
      }
      const aim = (param, v) => param.setTargetAtTime(v, t, jump ? 0.003 : BASELINE.lag);
      const pitch = (param, v) => {
        if (jump) {
          param.cancelScheduledValues(t);
          param.setValueAtTime(v, t);
        } else param.setTargetAtTime(v, t, BASELINE.lag);
      };
      motors.forEach((M, i) => {
        const hz = Math.max(1, f.hz?.[i] ?? BASELINE.fsMax * f.rpmT[i]);
        aim(M.level.gain, clamp01(hz / BASELINE.fsMax) ** 1.1);
        pitch(M.turn.frequency, hz);
        for (const { h, o, g } of M.tones) {
          pitch(o.frequency, Math.min(20000, h * hz));
          aim(g.gain, toneAmp(h, hz));
        }
      });
      master.gain.setTargetAtTime(MATCH_GAIN * gain, t, jump ? 0.01 : 0.05);
    }
    function stop() {
      for (const s of sources) s.stop();
      comp.disconnect();
    }
    return { drive, setVolume, stop };
  }

  // ---------------------------------------------------------------- the controller
  /* Holds the AudioContext and the voice for the page. The page calls frame() on every update with the session time it already
     keeps; nothing here has a clock. A browser lets a context run only after a gesture, so it is made when the toggle is
     switched on (a click), or at the first click or key after a page that remembered "on". */
  function createController(onState = () => {}) {
    let ctx = null;
    let voice = null;
    let enabled = false;
    let volume = 0.5;
    let tone = "matched";
    let lastT = null;
    let live = false;
    let lastFrame = 0;
    let watchdog = 0;
    let failed = false;

    function silence() {
      if (voice && live) voice.drive(null);
      live = false;
      lastT = null;
    }
    // The sound is a guest on the page: if it cannot start or breaks, it stops and says so once, and the page's clock goes on.
    function fail(err) {
      console.error("motor sound stopped", err);
      failed = true;
      release();
    }
    function ensure() {
      if (ctx || !enabled || failed) return !!ctx;
      const AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) { fail(new Error("no Web Audio in this browser")); return false; }
      // A browser without navigator.userActivation (Safari before 16.4) is tried anyway, and wake() resumes it at the next gesture.
      if (navigator.userActivation && !navigator.userActivation.hasBeenActive) return false;
      try {
        ctx = new AC();
        ctx.onstatechange = () => onState();
        voice = HISS[tone] ? createMatchedVoice(ctx, ctx.destination, HISS[tone]) : createVoice(ctx, ctx.destination, { ...BASELINE });
        voice.setVolume(volume);
        if (ctx.state === "suspended") ctx.resume().catch(() => {});
        // If the page stops calling frame() (a hidden tab stops animation frames), the last sound must not hang on.
        watchdog = setInterval(() => { if (live && performance.now() - lastFrame > 300) silence(); }, 150);
      } catch (err) {
        fail(err);
        return false;
      }
      return true;
    }
    function release() {
      clearInterval(watchdog);
      // Fade out first, so switching off in the middle of the sound does not cut it off with a click.
      const v = voice;
      const c = ctx;
      try {
        if (v) v.drive(null);
      } catch {
        // a voice that failed to build has nothing to fade
      }
      setTimeout(() => {
        if (v) v.stop();
        if (c) c.close().catch(() => {});
      }, 250);
      ctx = null;
      voice = null;
      live = false;
      lastT = null;
    }
    const wake = () => {
      if (!enabled) return;
      if (!ctx) ensure();
      else if (ctx.state !== "running") ctx.resume().catch(() => {});
    };
    addEventListener("pointerdown", wake, true);
    addEventListener("keydown", wake, true);

    return {
      /* Call from the toggle's own handler (a gesture). */
      setEnabled(on) {
        enabled = !!on;
        failed = false;
        if (enabled) ensure();
        else release();
      },
      /* "matched", "matched1" or "trainer". A voice already playing is replaced. Call from a gesture. */
      setTone(name) {
        const next = Object.hasOwn(HISS, name) || name === "trainer" ? name : "matched";
        if (next === tone) return;
        tone = next;
        if (!ctx) return;
        release();
        ensure();
      },
      setVolume(v) {
        volume = v;
        if (voice) voice.setVolume(v);
      },
      /* True when the sound is switched on but the browser has not yet let it start. */
      waiting() { return enabled && !failed && (!ctx || ctx.state !== "running"); },
      /* True when the sound could not start or broke, and has stopped. */
      failed() { return failed; },
      /* t: the page's session time. playing: the video is playing a clip. bb: the pack's flat blackbox series. */
      frame(bb, t, playing) {
        if (!enabled || !ensure()) return;
        lastFrame = performance.now();
        try {
          const f = playing ? motorFrame(bb, t) : null;
          if (!f) {
            silence();
            return;
          }
          // A seek, a loop, or the first frame after silence lands without a glide.
          const jump = !live || lastT === null || t < lastT || t - lastT > GAP;
          lastT = t;
          live = true;
          voice.drive(f, jump);
        } catch (err) {
          fail(err);
        }
      },
    };
  }

  const api = { BASELINE, LAYOUT, MOTOR_TOP, MAX_HZ, BIN, shaftHz, binAt, motorSource, motorFrame, createVoice, createMatchedVoice, shapedNoise, toneAmp, HISS, createController };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  else window.workbenchMotor = api;
})();
