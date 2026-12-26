package orchestration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// A browser cannot start inside a worker's sandbox: it aborts, and macOS shows
// the owner a crash dialog. The worker names the page and Lana, outside the
// sandbox, takes the picture.
const (
	shotSuffix  = ".shot.json"
	maxShots    = 12
	shotTimeout = 40 * time.Second
)

const shotInstructions = `
Never start a browser: your sandbox blocks it and the owner sees a crash dialog. For a picture of a web page that opens from a file, save <name>` + shotSuffix + ` in LANA_EVIDENCE_DIR and Lana takes the picture after you finish. page is a path in the project folder; the rest is optional: {"page":"index.html","caption":"Filled in","width":1440,"height":900,"dark":false,"script":"JavaScript that fills in sample data"}. Use one file per picture, also for phone width (390).`

type pageShot struct {
	Page    string `json:"page"`
	Caption string `json:"caption"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Dark    bool   `json:"dark"`
	Script  string `json:"script"`
}

// shoot records the picture that a .shot.json file asks for.
func (b *evidenceBatch) shoot(name string, r io.Reader, work, workspace string) {
	var shot pageShot
	title := strings.TrimSuffix(name, shotSuffix)
	if err := json.NewDecoder(io.LimitReader(r, 256<<10)).Decode(&shot); err != nil {
		b.reject(title, fmt.Errorf("read the picture request: %w", err))
		return
	}
	if shot.Caption != "" {
		title = shot.Caption
	}
	// The first root of openEvidenceInput is the project folder here.
	page, err := openEvidenceInput(shot.Page, nil, work, workspace)
	if err != nil {
		b.reject(title, fmt.Errorf("page %q: %w", shot.Page, err))
		return
	}
	_ = page.Close()
	ctx, cancel := context.WithTimeout(context.Background(), shotTimeout)
	defer cancel()
	png, err := capturePage(ctx, page.Name(), shot)
	if err != nil {
		b.reject(title, fmt.Errorf("take the picture of %s: %w", shot.Page, err))
		return
	}
	b.record(title, "image", "runtime", bytes.NewReader(png), "")
}

func findBrowser() string {
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// capturePage opens a local file in a headless browser without a network and
// returns a picture of the whole page.
func capturePage(ctx context.Context, path string, shot pageShot) ([]byte, error) {
	bin := findBrowser()
	if bin == "" {
		return nil, errors.New("no Chrome, Chromium, Edge or Brave on this device")
	}
	profile, err := os.MkdirTemp("", "lana-shot-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(profile) }()
	toBrowser, send, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	receive, fromBrowser, err := os.Pipe()
	if err != nil {
		_ = toBrowser.Close()
		_ = send.Close()
		return nil, err
	}
	// The dead proxy keeps the page, which a worker wrote, off the network.
	cmd := exec.CommandContext(ctx, bin, "--headless", "--remote-debugging-pipe", "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-sync", "--disable-extensions", "--mute-audio", "--hide-scrollbars",
		"--proxy-server=127.0.0.1:9", "--proxy-bypass-list=<-loopback>", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp")
	cmd.ExtraFiles = []*os.File{toBrowser, fromBrowser}
	cmd.WaitDelay = 3 * time.Second
	err = cmd.Start()
	_ = toBrowser.Close()
	_ = fromBrowser.Close()
	c := &cdpPipe{w: send, r: bufio.NewReader(receive)}
	defer func() { _ = send.Close(); _ = receive.Close() }()
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = receive.Close() })
	defer stop()
	defer func() {
		// Closing the pipe ends the browser; kill it if it does not listen.
		_ = send.Close()
		kill := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		kill.Stop()
	}()
	png, err := c.capture(path, shot)
	if ctx.Err() != nil {
		err = errors.New("the browser took too long")
	}
	return png, err
}

// cdpPipe speaks the DevTools protocol over --remote-debugging-pipe.
type cdpPipe struct {
	w       io.Writer
	r       *bufio.Reader
	id      int
	session string
	loaded  bool
}

type cdpMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *cdpPipe) read() (cdpMessage, error) {
	var m cdpMessage
	raw, err := c.r.ReadBytes(0)
	if err != nil {
		return m, fmt.Errorf("the browser stopped: %w", err)
	}
	err = json.Unmarshal(raw[:len(raw)-1], &m)
	c.loaded = c.loaded || m.Method == "Page.loadEventFired"
	return m, err
}

func (c *cdpPipe) call(method string, params, result any) error {
	c.id++
	raw, err := json.Marshal(struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
		SessionID string `json:"sessionId,omitempty"`
	}{c.id, method, params, c.session})
	if err != nil {
		return err
	}
	if _, err := c.w.Write(append(raw, 0)); err != nil {
		return err
	}
	for {
		m, err := c.read()
		if err != nil {
			return err
		}
		if m.ID != c.id {
			continue
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	}
}

func (c *cdpPipe) capture(path string, shot pageShot) ([]byte, error) {
	type obj = map[string]any
	size := func(v, def, low, high int) int {
		if v == 0 {
			v = def
		}
		return max(low, min(high, v))
	}
	width, height := size(shot.Width, 1440, 280, 2560), size(shot.Height, 900, 280, 2000)
	scheme := "light"
	if shot.Dark {
		scheme = "dark"
	}
	var target struct {
		TargetID  string `json:"targetId"`
		SessionID string `json:"sessionId"`
	}
	if err := c.call("Target.createTarget", obj{"url": "about:blank"}, &target); err != nil {
		return nil, err
	}
	if err := c.call("Target.attachToTarget", obj{"targetId": target.TargetID, "flatten": true}, &target); err != nil {
		return nil, err
	}
	c.session = target.SessionID
	for _, step := range []struct {
		method string
		params obj
	}{
		{"Page.enable", obj{}},
		{"Emulation.setDeviceMetricsOverride", obj{"width": width, "height": height, "deviceScaleFactor": 2, "mobile": width < 600}},
		{"Emulation.setEmulatedMedia", obj{"features": []obj{{"name": "prefers-color-scheme", "value": scheme}}}},
	} {
		if err := c.call(step.method, step.params, nil); err != nil {
			return nil, err
		}
	}
	c.loaded = false
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.call("Page.navigate", obj{"url": (&url.URL{Scheme: "file", Path: path}).String()}, &nav); err != nil {
		return nil, err
	}
	if nav.ErrorText != "" {
		return nil, errors.New(nav.ErrorText)
	}
	for !c.loaded {
		if _, err := c.read(); err != nil {
			return nil, err
		}
	}
	// The pause lets the page draw what the script changed.
	for _, js := range []string{shot.Script, "new Promise(r => setTimeout(r, 400))"} {
		if strings.TrimSpace(js) == "" {
			continue
		}
		var run struct {
			ExceptionDetails *struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if err := c.call("Runtime.evaluate", obj{"expression": js, "awaitPromise": true, "userGesture": true}, &run); err != nil {
			return nil, err
		}
		if e := run.ExceptionDetails; e != nil {
			return nil, fmt.Errorf("the script failed: %s", firstLine(e.Text+" "+e.Exception.Description, 300))
		}
	}
	var layout struct {
		Size struct {
			Height float64 `json:"height"`
		} `json:"cssContentSize"`
	}
	if err := c.call("Page.getLayoutMetrics", obj{}, &layout); err != nil {
		return nil, err
	}
	full := max(height, min(6000, int(layout.Size.Height+0.5)))
	var pic struct {
		Data string `json:"data"`
	}
	if err := c.call("Page.captureScreenshot", obj{"format": "png", "captureBeyondViewport": true, "clip": obj{"x": 0, "y": 0, "width": width, "height": full, "scale": 1}}, &pic); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(pic.Data)
}
