// Package docker_test smoke tests the container: the image started by the
// shipped compose file, with the shipped example config, on invented data and an
// invented Anam.
//
// It runs when FPV_SMOKE_IMAGE names a built image, as the image
// workflow (image.workflow.yml) does. Without Docker,
// FPV_SMOKE_BINARY (a built workbench) with FPV_SMOKE_DECODER (blackbox_decode)
// runs the same requests against a local process, which checks the data and the
// expectations but nothing about the image. With neither it skips.
package docker_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	session = "2000-01-01-synthetic"
	token   = "invented-smoke-token-not-a-secret"
	start   = "2000-01-01T12:00:00+00:00"
)

// box is where the workbench under test runs.
type box interface {
	// up starts serve and returns its base URL.
	up(t *testing.T) string
	// run runs a workbench command beside the running serve and returns stdout.
	run(t *testing.T, args ...string) []byte
	restart(t *testing.T)
}

// evidence is the invented session: where its files are and what they hash to.
type evidence struct{ bbl, radio, clip file }

type file struct{ path, sha256 string }

func TestSmoke(t *testing.T) {
	t.Parallel()
	image, binary := os.Getenv("FPV_SMOKE_IMAGE"), os.Getenv("FPV_SMOKE_BINARY")
	if image == "" && binary == "" {
		t.Skip("set FPV_SMOKE_IMAGE to a built image, or FPV_SMOKE_BINARY to a built workbench")
	}
	dir := tempDir(t)
	data := filepath.Join(dir, "data")
	ev := writeEvidence(t, data, image)
	tokenFile := filepath.Join(dir, "reader.token")
	write(t, tokenFile, []byte(token+"\n"))

	var b box
	if image != "" {
		b = newComposed(t, image, dir, tokenFile, fakeAnam(t, "0.0.0.0:0", ev))
	} else {
		b = newLocal(t, binary, dir, tokenFile, fakeAnam(t, "127.0.0.1:0", ev))
	}
	base := b.up(t)
	explore(t, b, base, ev)
}

// explore is what an owner does with a fresh machine: open the page, play a clip,
// run extract, and see the telemetry and lanes.
func explore(t *testing.T, b box, base string, ev evidence) {
	t.Helper()
	waitFor(t, base+"/api/status", `"answering":true`)
	status := get(t, base+"/api/status", 200, "")
	for _, tool := range []string{"decoder", "ffmpeg"} {
		var s struct {
			Tools map[string]struct{ Version, Problem string }
		}
		unmarshal(t, status, &s)
		if s.Tools[tool].Version == "" {
			t.Fatalf("%s has no version: %s", tool, status)
		}
	}
	var report struct{ OK bool }
	doctor := b.run(t, "doctor", "--json")
	unmarshal(t, doctor, &report)
	if !report.OK {
		t.Fatalf("doctor: %s", doctor)
	}
	get(t, base+"/", 200, "<html")
	get(t, base+"/static/app.js", 200, "")
	get(t, base+"/api/sessions", 200, "session:"+session)

	bbID, txID, clipID := "bblog:"+ev.bbl.sha256[:12]+"/1", "txlog:"+ev.radio.sha256[:12], "rec:"+ev.clip.sha256[:12]
	bb, tx := base+"/api/bb?id="+bbID, base+"/api/tx?id="+txID
	video := base + "/video/" + ev.clip.sha256[:12]

	// A fresh cache: serve makes a clip when it is first opened, and decodes nothing.
	get(t, bb, 404, "no decoded log")
	first := get(t, video, 200, "ftyp")

	var extracted struct {
		OK      bool
		Summary struct{ OK, Failed int }
	}
	out := b.run(t, "extract", session)
	unmarshal(t, out, &extracted)
	if !extracted.OK || extracted.Summary.Failed != 0 || extracted.Summary.OK == 0 {
		t.Fatalf("extract: %s", out)
	}

	get(t, bb, 200, `"gr":[`)
	get(t, tx, 200, `"rq":[`)
	get(t, base+"/api/v2/lanes?id="+clipID, 200, `"lanes":[{`)
	get(t, base+"/api/session?id=session:"+session, 200, `"has_csv":true`)
	ranged(t, video)

	b.restart(t)
	waitFor(t, base+"/api/status", `"answering":true`)
	get(t, bb, 200, `"gr":[`)
	if again := get(t, video, 200, "ftyp"); !bytes.Equal(first, again) {
		t.Fatal("the clip changed across a restart, so the cache did not hold it")
	}
}

// composed runs the image with deploy/docker/compose.yaml.
type composed struct {
	image string
	files []string
	env   []string
	port  int
}

func newComposed(t *testing.T, image, dir, tokenFile string, anam int) *composed {
	t.Helper()
	cache, config, override := filepath.Join(dir, "cache"), filepath.Join(dir, "config.yaml"), filepath.Join(dir, "override.yaml")
	mkdir(t, cache)
	// The container writes here as 99:100, which is not the user running the test.
	chmod(t, cache, 0o777)
	writeConfig(t, config, map[string]string{"anam_url": fmt.Sprintf("http://host.docker.internal:%d", anam)})
	write(t, override, []byte("services:\n  workbench:\n    extra_hosts:\n      - host.docker.internal:host-gateway\n"))
	compose, err := filepath.Abs("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c := &composed{image: image, files: []string{"compose", "-p", "fpv-smoke", "-f", compose, "-f", override}, port: freePort(t)}
	c.env = append(os.Environ(), "FPV_IMAGE="+image, "FPV_DATA="+filepath.Join(dir, "data"), "FPV_CACHE="+cache,
		"FPV_CONFIG="+config, "FPV_TOKEN_FILE="+tokenFile, fmt.Sprintf("FPV_PORT=%d", c.port))
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := c.compose("logs", "--no-color")
			t.Logf("container logs:\n%s", logs)
		}
		// The cache's files belong to 99:100, so a container removes them.
		if out, err := docker(nil, "run", "--rm", "-u", "0", "-v", cache+":/c", "--entrypoint", "find", image, "/c", "-mindepth", "1", "-delete"); err != nil {
			t.Logf("emptying the cache: %v: %s", err, out)
		}
		if out, err := c.compose("down", "--timeout", "20"); err != nil {
			t.Errorf("compose down: %v: %s", err, out)
		}
	})
	return c
}

func (c *composed) compose(args ...string) ([]byte, error) {
	return docker(c.env, append(append([]string{}, c.files...), args...)...)
}

func (c *composed) must(t *testing.T, args ...string) []byte {
	t.Helper()
	out, err := c.compose(args...)
	if err != nil {
		t.Fatalf("docker compose %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return out
}

func (c *composed) up(t *testing.T) string {
	t.Helper()
	c.refusesMissingToken(t)
	c.must(t, "up", "-d", "--no-build")
	c.confined(t)
	return fmt.Sprintf("http://127.0.0.1:%d", c.port)
}

// refusesMissingToken proves a token path with nothing at it stops the start,
// and that Docker does not make a folder there.
func (c *composed) refusesMissingToken(t *testing.T) {
	t.Helper()
	missing := filepath.Join(t.TempDir(), "no-such.token")
	env := append(append([]string{}, c.env...), "FPV_TOKEN_FILE="+missing)
	out, err := docker(env, append(append([]string{}, c.files...), "up", "-d", "--no-build")...)
	if err == nil {
		t.Fatalf("started without a token file: %s", out)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("Docker made a folder at the missing token path")
	}
}

// confined checks who the container runs as and what it may write.
func (c *composed) confined(t *testing.T) {
	t.Helper()
	script := `id -u; id -g; touch /mnt/Projects/fpv/x 2>/dev/null && echo data-writable; touch /x 2>/dev/null && echo root-writable; true`
	cmd := exec.Command("docker", append(append([]string{}, c.files...), "exec", "-T", "workbench", "sh", "-c", script)...)
	cmd.Env = c.env
	if got := strings.Fields(string(stdout(t, cmd))); strings.Join(got, " ") != "99 100" {
		t.Fatalf("want uid 99, gid 100 and nothing writable, got %q", got)
	}
}

func (c *composed) run(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("docker", append(append([]string{}, c.files...), append([]string{"exec", "-T", "workbench", "workbench"}, args...)...)...)
	cmd.Env = c.env
	return stdout(t, cmd)
}

func (c *composed) restart(t *testing.T) {
	t.Helper()
	c.must(t, "restart", "workbench")
}

// local runs a built workbench as a process, with the data folder made read only.
type local struct {
	binary string
	env    []string
	port   int
	serve  *exec.Cmd
}

func newLocal(t *testing.T, binary, dir, tokenFile string, anam int) *local {
	t.Helper()
	data, config := filepath.Join(dir, "data"), filepath.Join(dir, "config.yaml")
	l := &local{binary: binary, port: freePort(t)}
	writeConfig(t, config, map[string]string{
		"data_root": data, "cache_dir": filepath.Join(dir, "cache"), "token_file": tokenFile,
		"anam_url": fmt.Sprintf("http://127.0.0.1:%d", anam), "listen_address": fmt.Sprintf("127.0.0.1:%d", l.port),
	})
	appendLine(t, config, "blackbox_decode: "+os.Getenv("FPV_SMOKE_DECODER"))
	l.env = append(os.Environ(), "FPV_WORKBENCH_CONFIG="+config)
	setModes(t, data, 0o555, 0o444)
	t.Cleanup(func() { setModes(t, data, 0o755, 0o644) })
	t.Cleanup(func() { l.stop(t) })
	return l
}

func (l *local) up(t *testing.T) string {
	t.Helper()
	l.serve = exec.Command(l.binary, "serve")
	l.serve.Env, l.serve.Stdout, l.serve.Stderr = l.env, os.Stderr, os.Stderr
	if err := l.serve.Start(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", l.port)
}

func (l *local) stop(t *testing.T) {
	t.Helper()
	if l.serve == nil {
		return
	}
	if err := l.serve.Process.Signal(os.Interrupt); err != nil {
		t.Error(err)
	}
	if err := l.serve.Wait(); err != nil {
		t.Error(err)
	}
	l.serve = nil
}

func (l *local) restart(t *testing.T) {
	t.Helper()
	l.stop(t)
	l.up(t)
}

func (l *local) run(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(l.binary, args...)
	cmd.Env = l.env
	return stdout(t, cmd)
}

func docker(env []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = env
	return cmd.CombinedOutput()
}

func stdout(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s\n%s", strings.Join(cmd.Args, " "), err, out.String(), errs.String())
	}
	return out.Bytes()
}

// writeEvidence makes the session folder: a blackbox log, a radio log and a clip
// with a sound track, all invented.
func writeEvidence(t *testing.T, data, image string) evidence {
	t.Helper()
	root := filepath.Join(data, "flights", session, "evidence")
	for _, sub := range []string{"blackbox", "RadioLogs", "video"} {
		mkdir(t, filepath.Join(root, sub))
	}
	write(t, filepath.Join(root, "blackbox", "btfl_001.bbl"), blackboxLog(1000))
	write(t, filepath.Join(root, "RadioLogs", "synthetic.csv"), radioLog(40))
	makeClip(t, filepath.Join(root, "video"), image)
	hashed := func(parts ...string) file {
		b, err := os.ReadFile(filepath.Join(append([]string{root}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		return file{"flights/" + session + "/evidence/" + strings.Join(parts, "/"), hex.EncodeToString(sum[:])}
	}
	return evidence{hashed("blackbox", "btfl_001.bbl"), hashed("RadioLogs", "synthetic.csv"), hashed("video", "clip.mov")}
}

// makeClip makes a three second test picture with a tone, with the image's
// ffmpeg when there is one.
func makeClip(t *testing.T, dir, image string) {
	t.Helper()
	args := []string{"-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=30:duration=3",
		"-f", "lavfi", "-i", "sine=duration=3", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "pcm_s16le", "-shortest"}
	cmd := exec.Command("ffmpeg", append(args, filepath.Join(dir, "clip.mov"))...)
	if image != "" {
		user := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
		run := []string{"run", "--rm", "-u", user, "-v", dir + ":/out", "--entrypoint", "ffmpeg", image}
		cmd = exec.Command("docker", append(run, append(args, "/out/clip.mov")...)...)
	}
	stdout(t, cmd)
}

// blackboxLog is a Betaflight log of invented I frames, 4 ms apart, each field
// written without a predictor.
func blackboxLog(frames int) []byte {
	names := []string{"loopIteration", "time", "rcCommand[0]", "rcCommand[1]", "rcCommand[2]", "rcCommand[3]",
		"vbatLatest", "amperageLatest", "gyroADC[0]", "gyroADC[1]", "gyroADC[2]", "accSmooth[0]", "accSmooth[1]", "accSmooth[2]",
		"motor[0]", "motor[1]", "motor[2]", "motor[3]"}
	list := func(value string) string {
		return strings.TrimSuffix(strings.Repeat(value+",", len(names)), ",")
	}
	var b bytes.Buffer
	for _, h := range []string{
		"Product:Blackbox flight data recorder by Nicholas Sherlock", "Data version:2", "I interval:1", "P interval:1/1",
		"Field I name:" + strings.Join(names, ","), "Field I signed:" + list("1"), "Field I predictor:" + list("0"),
		"Field I encoding:" + list("0"), "Field P predictor:" + list("0"), "Field P encoding:" + list("0"),
		"Firmware type:Cleanflight", "Firmware revision:Betaflight 4.5.0 (0000000) SYNTHETIC", "vbat_scale:110", "acc_1G:2048",
	} {
		b.WriteString("H " + h + "\n")
	}
	for i := range frames {
		b.WriteByte('I')
		swing := int64(i%100 - 50)
		for _, v := range []int64{int64(i), int64(1_000_000 + i*4000), swing, -swing, swing / 2, 1300 + swing,
			1600, 500, swing, -swing, swing / 2, 10, -10, 2048, 1200, 1210, 1220, 1230} {
			signedVB(&b, v)
		}
	}
	b.WriteString("E\xffEnd of log\x00")
	return b.Bytes()
}

// signedVB writes a zigzag variable byte integer.
func signedVB(b *bytes.Buffer, v int64) {
	u := uint32(v<<1) ^ uint32(v>>63)
	for u > 127 {
		b.WriteByte(byte(u) | 0x80)
		u >>= 7
	}
	b.WriteByte(byte(u))
}

// radioLog is an EdgeTX log with a row every 100 ms.
func radioLog(rows int) []byte {
	var b bytes.Buffer
	b.WriteString("Date,Time,1RSS(dBm),RQly(%),TQly(%),TPWR(mW),FM,CH1(us),CH2(us),CH3(us),CH4(us)\n")
	for i := range rows {
		fmt.Fprintf(&b, "2000-01-01,12:00:%02d.%03d,-60,100,100,100,ACRO,1500,1500,1300,1500\n", i/10, i%10*100)
	}
	return b.Bytes()
}

// fakeAnam answers for the invented session, to a caller with the token, and
// returns its port.
func fakeAnam(t *testing.T, address string, ev evidence) int {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	facts := anamFacts(ev)
	srv := &httptest.Server{Listener: listener, Config: &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = io.WriteString(w, "ready\n")
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v0.0.0", "subject": "matt-fpv", "w": 1})
			return
		}
		typ, entries := r.URL.Query().Get("type"), []map[string]any{}
		for i, payload := range facts[typ] {
			entries = append(entries, map[string]any{"facet_id": fmt.Sprintf("%s-%d", typ, i), "type": typ, "status": "admitted", "payload": payload})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"w": 1, "entries": entries})
	})}}
	srv.Start()
	t.Cleanup(srv.Close)
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("not a TCP listener")
	}
	return addr.Port
}

func anamFacts(ev evidence) map[string][]map[string]any {
	id, clip, bb := "session:"+session, "rec:"+ev.clip.sha256[:12], "bblog:"+ev.bbl.sha256[:12]+"/1"
	evidenceFile := func(f file) map[string]any { return map[string]any{"path": f.path, "sha256": f.sha256} }
	return map[string][]map[string]any{
		"activity.session": {{"id": id, "title": "Synthetic", "at": start, "ended_at": "2000-01-01T12:05:00+00:00"}},
		"activity.flight": {{"id": "flight:synthetic", "at": start, "session_id": id,
			"recordings": []map[string]any{{"recording_id": clip}}, "arms": []map[string]any{{"log_id": bb}}}},
		"media.recording":            {{"id": clip, "at": start, "session_id": id, "kind": "onboard", "path": ev.clip.path, "sha256": ev.clip.sha256}},
		"activity.flight.betaflight": {{"id": bb, "at": start, "log_index": 1, "file": evidenceFile(ev.bbl)}},
		"activity.flight.edgetx":     {{"id": "txlog:" + ev.radio.sha256[:12], "at": start, "context": "flight", "file": evidenceFile(ev.radio)}},
	}
}

// writeConfig writes the shipped example config with some of its keys replaced.
func writeConfig(t *testing.T, path string, set map[string]string) {
	t.Helper()
	example, err := os.ReadFile("config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lines, replaced := strings.Split(string(example), "\n"), 0
	for i, line := range lines {
		key, _, _ := strings.Cut(line, ":")
		if value, ok := set[key]; ok {
			lines[i], replaced = key+": "+value, replaced+1
		}
	}
	if replaced != len(set) {
		t.Fatalf("the example config has %d of the keys %v", replaced, set)
	}
	write(t, path, []byte(strings.Join(lines, "\n")))
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, append(b, []byte("\n"+line+"\n")...))
}

// tempDir is a temporary folder another user can read into. Unlike t.TempDir it
// does not fail the test over a file the container's user left behind.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fpv-smoke-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Log(err)
		}
	})
	chmod(t, dir, 0o755)
	return dir
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// write makes a file every user may read, whatever the umask is.
func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	chmod(t, path, 0o644)
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func setModes(t *testing.T, root string, dirMode, fileMode os.FileMode) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(path, dirMode)
		}
		return os.Chmod(path, fileMode)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("not a TCP listener")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr.Port
}

func fetch(url, byteRange string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, nil, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	body, err := io.ReadAll(res.Body)
	if closeErr := res.Body.Close(); err == nil {
		err = closeErr
	}
	return res.StatusCode, body, err
}

// get wants one status and a part of the body, and returns the body.
func get(t *testing.T, url string, status int, part string) []byte {
	t.Helper()
	code, body, err := fetch(url, "")
	if err != nil {
		t.Fatal(err)
	}
	if code != status || !bytes.Contains(body, []byte(part)) {
		t.Fatalf("GET %s: HTTP %d, want %d with %q: %.300s", url, code, status, part, body)
	}
	t.Logf("GET %s: HTTP %d, %d bytes", url, code, len(body))
	return body
}

func ranged(t *testing.T, url string) {
	t.Helper()
	code, body, err := fetch(url, "bytes=0-99")
	if err != nil || code != http.StatusPartialContent || len(body) != 100 {
		t.Fatalf("range request: HTTP %d, %d bytes, %v", code, len(body), err)
	}
}

func waitFor(t *testing.T, url, part string) {
	t.Helper()
	var last string
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		code, body, err := fetch(url, "")
		if err == nil && code == http.StatusOK && bytes.Contains(body, []byte(part)) {
			return
		}
		last = fmt.Sprintf("HTTP %d %.300s %v", code, body, err)
	}
	t.Fatalf("GET %s never held %q: %s", url, part, last)
}

func unmarshal(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%v: %.300s", err, b)
	}
}
