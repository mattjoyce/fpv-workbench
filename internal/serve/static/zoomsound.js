// Zoom sound (card 7.2): the field recorder's stereo mix, played in step with the video in place of the goggles'
// own track. The video is the clock. The recording's `start` is its first sample on the radio clock (from its
// media.recording fact), so the sound's place is the page's session time less that. This file holds the choice of
// recording and the following; app.js hands it the time and whether the picture is moving.
(() => {
  const SEEK_S = 0.3; // further out than this, the sound jumps
  const SLACK_S = 0.05; // a gap past this bends the rate until it is closed
  const CLOSED_S = 0.015;
  const BEND = 0.05; // by this much of the video's rate
  const LEAD_MAX_S = 1; // a jump aims ahead by the time the last one took, up to this

  // Only a recording placed on the radio clock can be laid beside the video. A time the recorder or a person
  // stated may be minutes out.
  const usable = (recordings) =>
    (recordings ?? []).filter((r) => r.kind === "sound" && r.audio_url && r.timing?.basis === "synced" && Number.isFinite(r.start)).sort((a, b) => a.start - b.start);
  const covering = (list, t) => list.findLast((r) => t >= r.start && (!(r.duration_s > 0) || t < r.start + r.duration_s)) ?? null;
  // err is how far the sound is ahead of the picture, in seconds, and bend the last answer: 1 to play faster,
  // -1 slower, 0 at the video's rate. The bend is one fixed step, held until the gap closes, because a browser
  // that is handed a new rate on every frame stops keeping to any.
  const correct = (err, bend) => {
    if (Math.abs(err) > SEEK_S) return { seek: true, bend: 0 };
    if (bend === 0) return { seek: false, bend: Math.abs(err) > SLACK_S ? -Math.sign(err) : 0 };
    return { seek: false, bend: err * bend > -CLOSED_S ? 0 : bend };
  };
  // What the fact says the placement is good to, or nothing.
  const bound = (r) => {
    const ms = (Date.parse(r.timing?.latest) - Date.parse(r.timing?.earliest)) / 2;
    return Number.isFinite(ms) ? ` Start placed to within ${Math.round(ms)} ms.` : "";
  };

  function createController(audio, video, say, onState) {
    let on = false;
    let list = [];
    let current = null;
    let failed = false;
    let blocked = false;
    let lead = 0;
    let jumped = 0;
    let bend = 0;
    let base = null; // the video's rate as last followed
    let said = null;
    let state = null;
    const note = (text) => {
      if (text === said) return;
      said = text;
      say(text);
    };
    const avail = (next) => {
      if (next === state) return;
      state = next;
      if (onState) onState(next);
    };
    const stop = () => {
      if (!audio.paused) audio.pause();
    };
    const drop = () => {
      stop();
      current = null;
      failed = false;
      blocked = false;
      lead = 0;
      jumped = 0;
      bend = 0;
      if (audio.getAttribute("src")) {
        audio.removeAttribute("src");
        audio.load();
      }
    };
    const setRate = (r) => {
      if (audio.playbackRate !== r) audio.playbackRate = r;
    };
    const jump = (to, rate) => {
      base = rate;
      bend = 0;
      setRate(rate);
      jumped = performance.now();
      audio.currentTime = to + lead * rate;
    };
    audio.addEventListener("seeked", () => {
      if (jumped) lead = Math.min(LEAD_MAX_S, (performance.now() - jumped) / 1000);
      jumped = 0;
    });
    audio.addEventListener("error", () => {
      if (audio.getAttribute("src")) failed = true;
    });

    return {
      setRecordings(recordings) {
        drop();
        list = usable(recordings);
        avail(list.length > 0 ? "ready" : "none");
      },
      setEnabled(value) {
        on = value;
        if (!on) drop();
      },
      setVolume(v) {
        audio.volume = v;
      },
      // t is the session time on screen, and playing says the picture is moving.
      frame(t, playing) {
        const has = list.length > 0;
        const r = has ? covering(list, t) : null;
        let next = "none";
        if (has) next = r ? "ready" : "gap";
        avail(next);
        const active = on && has;
        video.muted = active;
        if (!active || !r) {
          stop();
          note("");
          return;
        }
        if (r !== current) {
          drop();
          current = r;
          audio.src = r.audio_url; // the first request for a recording makes its mix
        }
        if (failed) {
          stop();
          note("The Zoom sound did not load. Reload the page to try again; if it still fails, the server log says why.");
          return;
        }
        if (audio.readyState < 1) {
          note("Preparing the Zoom sound. The first play mixes it, which can take a few minutes.");
          return;
        }
        note(blocked ? "Pause and play again to let the browser start the sound." : `Zoom recording, stereo mix.${bound(r)}`);
        const want = t - r.start;
        // Past the end of the mix, play() would start it again from the top.
        if (!playing || want >= audio.duration - 0.05) {
          stop();
          return;
        }
        // A refused start is asked again when the video next starts, not on every frame.
        if (audio.seeking || blocked) return;
        const rate = video.playbackRate;
        if (audio.paused) {
          jump(want, rate);
          audio.play().then(
            () => {
              blocked = false;
            },
            (e) => {
              blocked = e.name === "NotAllowedError";
            },
          );
          return;
        }
        // A change of speed leaves the sound at the old rate for a moment, so it jumps to catch up.
        const step = correct(audio.currentTime - want, bend);
        if (step.seek || rate !== base) {
          jump(want, rate);
          return;
        }
        bend = step.bend;
        setRate(rate * (1 + bend * BEND));
      },
      // The video is moving to another moment: the sound waits for it.
      hold: stop,
      // A new start of the video, which a person asked for, may let a refused sound start.
      retry() {
        blocked = false;
      },
    };
  }

  window.workbenchZoom = { createController, usable, covering, correct };
})();
