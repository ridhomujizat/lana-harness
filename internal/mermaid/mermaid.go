// Package mermaid renders Mermaid diagrams to SVG in the daemon with Pele, the
// lightweight Mermaid renderer Obsidian uses (MIT), running in goja.
package mermaid

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
)

// PeleVersion is the version of the vendored Pele browser bundle. The web UI
// package.json must name the same version, so the web and daemon copies stay in
// step.
const PeleVersion = "1.13.0"

// MaxSourceBytes is the largest diagram source Render accepts.
const MaxSourceBytes = 64 << 10

// Theme names accepted by Render.
const (
	ThemeLight = "light"
	ThemeDark  = "dark"
)

const (
	poolSize      = 2
	renderTimeout = 3 * time.Second
	cacheCapacity = 256
)

var (
	// ErrTooLarge reports that the diagram source exceeds MaxSourceBytes.
	ErrTooLarge = errors.New("mermaid: source is too large")
	// ErrTimeout reports that a render exceeded its time limit.
	ErrTimeout = errors.New("mermaid: render timed out")
	// ErrInvalidTheme reports a theme name other than light or dark.
	ErrInvalidTheme = errors.New("mermaid: theme must be light or dark")
	// errInterruptTimeout is the value passed to vm.Interrupt on the time limit.
	errInterruptTimeout = errors.New("mermaid: timeout")
	// errNoPele reports that the embedded bundle did not define the renderer.
	errNoPele = errors.New("mermaid: pele bundle did not define render")
)

//go:embed pele/pele.global.js
var peleBundle string

// Result is the SVG output of one render.
type Result struct {
	SVG    string  `json:"svg"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Type   string  `json:"type"`
}

// SyntaxError reports a PeleError thrown while parsing or rendering a diagram.
type SyntaxError struct {
	Message string
	Code    string
}

func (e SyntaxError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "mermaid syntax error"
}

// As lets errors.As match both *SyntaxError and SyntaxError targets.
func (e *SyntaxError) As(target any) bool {
	if t, ok := target.(*SyntaxError); ok {
		*t = *e
		return true
	}
	return false
}

// runtimeSlot holds one goja runtime of the pool. vm is nil until the slot is
// used for the first time or after an interrupted run drops it.
type runtimeSlot struct {
	vm *goja.Runtime
}

// Renderer renders Mermaid diagrams with a small pool of goja runtimes, an LRU
// cache, and a time limit. A Renderer is safe for concurrent use.
type Renderer struct {
	slots   chan *runtimeSlot
	timeout time.Duration
	cache   *resultCache
	runs    atomic.Int64

	once       sync.Once
	program    *goja.Program
	programErr error
}

// NewRenderer creates a renderer with two lazily loaded goja runtimes and a
// 256-entry result cache. A Renderer is safe for concurrent use.
func NewRenderer() *Renderer {
	r := &Renderer{
		slots:   make(chan *runtimeSlot, poolSize),
		timeout: renderTimeout,
		cache:   newResultCache(cacheCapacity),
	}
	for i := 0; i < poolSize; i++ {
		r.slots <- &runtimeSlot{}
	}
	return r
}

// Render renders source to SVG with theme ("light" is the default; "dark" is
// the other accepted value). The source is limited to MaxSourceBytes. A run
// that exceeds the render timeout or whose ctx is cancelled is interrupted and
// its runtime dropped.
func (r *Renderer) Render(ctx context.Context, source, theme string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(source) > MaxSourceBytes {
		return Result{}, ErrTooLarge
	}
	palette, err := paletteFor(theme)
	if err != nil {
		return Result{}, err
	}
	key := cacheKey(palette.name, source)
	if result, ok := r.cache.get(key); ok {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	result, err := r.renderJS(ctx, source, palette)
	if err != nil {
		return Result{}, err
	}
	r.cache.put(key, result)
	return result, nil
}

func (r *Renderer) renderJS(ctx context.Context, source string, palette themePalette) (Result, error) {
	select {
	case slot := <-r.slots:
		defer func() { r.slots <- slot }()
		return r.renderSlot(ctx, slot, source, palette)
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func (r *Renderer) renderSlot(ctx context.Context, slot *runtimeSlot, source string, palette themePalette) (Result, error) {
	vm := slot.vm
	if vm == nil {
		loaded, err := r.newRuntime()
		if err != nil {
			return Result{}, err
		}
		vm = loaded
		slot.vm = vm
	}

	done := make(chan struct{})
	stopped := make(chan error, 1)
	go r.watch(ctx, vm, done, stopped)

	r.runs.Add(1)
	result, err := callRender(vm, source, palette)
	close(done)
	cause := <-stopped
	if cause != nil {
		slot.vm = nil
		if errors.Is(cause, errInterruptTimeout) {
			return Result{}, ErrTimeout
		}
		return Result{}, cause
	}
	if err != nil {
		var interrupted *goja.InterruptedError
		if errors.As(err, &interrupted) {
			slot.vm = nil
			return Result{}, ErrTimeout
		}
		return Result{}, err
	}
	return result, nil
}

func (r *Renderer) watch(ctx context.Context, vm *goja.Runtime, done <-chan struct{}, stopped chan<- error) {
	timer := time.NewTimer(r.timeout)
	defer timer.Stop()
	select {
	case <-done:
		stopped <- nil
	case <-timer.C:
		vm.Interrupt(errInterruptTimeout)
		stopped <- errInterruptTimeout
	case <-ctx.Done():
		vm.Interrupt(ctx.Err())
		stopped <- ctx.Err()
	}
}

func (r *Renderer) newRuntime() (*goja.Runtime, error) {
	program, err := r.bundle()
	if err != nil {
		return nil, err
	}
	vm := goja.New()
	if _, err := vm.RunProgram(program); err != nil {
		return nil, fmt.Errorf("mermaid: load pele bundle: %w", err)
	}
	return vm, nil
}

func (r *Renderer) bundle() (*goja.Program, error) {
	r.once.Do(func() {
		r.program, r.programErr = goja.Compile("pele.global.js", peleBundle, false)
	})
	if r.programErr != nil {
		return nil, fmt.Errorf("mermaid: compile pele bundle: %w", r.programErr)
	}
	return r.program, nil
}

func callRender(vm *goja.Runtime, source string, palette themePalette) (Result, error) {
	peleVal := vm.Get("pele")
	if peleVal == nil || goja.IsUndefined(peleVal) || goja.IsNull(peleVal) {
		return Result{}, errNoPele
	}
	renderVal := peleVal.ToObject(vm).Get("render")
	render, ok := goja.AssertFunction(renderVal)
	if !ok {
		return Result{}, errNoPele
	}
	options := vm.NewObject()
	if err := options.Set("fontFamily", palette.font); err != nil {
		return Result{}, fmt.Errorf("mermaid: set render options: %w", err)
	}
	out, err := render(goja.Undefined(), vm.ToValue(source), options)
	if err != nil {
		return Result{}, mapRenderError(err)
	}
	if out == nil || goja.IsUndefined(out) || goja.IsNull(out) {
		return Result{}, errors.New("mermaid: pele.render returned no result")
	}
	obj := out.ToObject(vm)
	svg := objectString(obj, "svg")
	if svg == "" {
		return Result{}, errors.New("mermaid: pele.render returned an empty svg")
	}
	return Result{
		SVG:    applyTheme(svg, palette),
		Width:  objectFloat(obj, "width"),
		Height: objectFloat(obj, "height"),
		Type:   objectString(obj, "type"),
	}, nil
}

// mapRenderError maps a thrown PeleError to *SyntaxError.
func mapRenderError(err error) error {
	var ex *goja.Exception
	if errors.As(err, &ex) {
		if obj, ok := ex.Value().(*goja.Object); ok && objectString(obj, "name") == "PeleError" {
			message := objectString(obj, "message")
			if message == "" {
				message = ex.Error()
			}
			return &SyntaxError{Message: message, Code: objectString(obj, "code")}
		}
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		return err
	}
	return fmt.Errorf("mermaid: render: %w", err)
}

func objectString(obj *goja.Object, name string) string {
	value := obj.Get(name)
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return ""
	}
	return value.String()
}

func objectFloat(obj *goja.Object, name string) float64 {
	value := obj.Get(name)
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return 0
	}
	return value.ToFloat()
}

func cacheKey(theme, source string) [sha256.Size]byte {
	return sha256.Sum256([]byte(theme + "\x00" + source))
}
