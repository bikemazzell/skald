package gui

import (
	"context"
	"io"
	"strings"

	"gioui.org/app"
	"gioui.org/io/clipboard"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/bikemazzell/skald/internal/audio"
	"github.com/bikemazzell/skald/internal/listen"
	"github.com/bikemazzell/skald/internal/models"
	"github.com/bikemazzell/skald/internal/sherpa"
	"github.com/bikemazzell/skald/internal/speak"
)

type result struct {
	phrase, status string
	err            error
	missingVoice   bool
}

type worker struct {
	cancel  context.CancelFunc
	done    chan struct{}
	results chan result
}

type desktop struct {
	window app.Window
	state
	modelsDir string
	threads   int
	active    *worker
	closed    chan struct{}

	// The active worker owns these models until done closes.
	voice        *sherpa.Voice
	rec          *sherpa.Recognizer
	vad          *sherpa.VAD
	voiceMissing bool

	editor                     widget.Editor
	record, copy, clear, speak widget.Clickable
	language                   widget.Enum
	theme                      *material.Theme
}

// Run opens the Linux desktop window and returns when the window closes.
func Run(ctx context.Context, modelsDir string, threads int) error {
	if ctx.Err() != nil {
		return nil
	}
	d := desktop{modelsDir: modelsDir, threads: threads, closed: make(chan struct{}), theme: material.NewTheme()}
	d.language.Value = "en"
	d.window.Option(app.Title("Skald"), app.Size(unit.Dp(640), unit.Dp(400)), app.MinSize(unit.Dp(320), unit.Dp(180)))
	defer d.close()
	defer context.AfterFunc(ctx, d.window.Invalidate)()
	var ops op.Ops
	for {
		switch e := d.window.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			d.frame(gtx)
			e.Frame(gtx.Ops)
		}
		if ctx.Err() != nil {
			d.window.Perform(system.ActionClose)
		}
	}
}

func (d *desktop) close() {
	close(d.closed)
	if d.active != nil {
		d.active.cancel()
		<-d.active.done
	}
	if d.voice != nil {
		d.voice.Close()
	}
	if d.rec != nil {
		d.rec.Close()
	}
	if d.vad != nil {
		d.vad.Close()
	}
}

func (d *desktop) start() {
	var run func(context.Context, context.CancelFunc, func(result) bool) result
	switch d.mode {
	case recording:
		d.status = "loading recognizer..."
		run = d.dictate
	case speaking:
		text := d.speakText(d.editor.Selection())
		if strings.TrimSpace(text) == "" {
			d.done()
			d.status = "Enter text to speak."
			return
		}
		lang := d.language.Value
		d.status = "speaking..."
		if d.voice == nil {
			d.status = "loading voice..."
		}
		run = func(ctx context.Context, _ context.CancelFunc, send func(result) bool) result {
			return d.say(ctx, text, lang, send)
		}
	default:
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	w := &worker{cancel: cancel, done: make(chan struct{}), results: make(chan result, 16)}
	d.active = w
	go func() {
		send := func(r result) bool {
			select {
			case w.results <- r:
				d.window.Invalidate()
				return true
			case <-d.closed:
				return false
			}
		}
		send(run(ctx, cancel, send))
		cancel()
		close(w.done)
		close(w.results)
		d.window.Invalidate()
	}()
}

func (d *desktop) dictate(ctx context.Context, cancel context.CancelFunc, send func(result) bool) result {
	var err error
	if d.rec == nil {
		d.rec, err = sherpa.NewRecognizer(d.modelsDir, d.threads)
		if err != nil {
			return result{err: err}
		}
	}
	if d.vad == nil {
		d.vad, err = sherpa.NewVAD(d.modelsDir)
		if err != nil {
			return result{err: err}
		}
	}
	if ctx.Err() != nil {
		return result{}
	}
	frames, wait, err := audio.Capture(ctx)
	if err != nil {
		return result{err: err}
	}
	send(result{status: "listening..."})
	err = listen.Run(ctx, frames, func() error { cancel(); return wait() }, d.vad, d.rec, func(phrase string) bool {
		return send(result{phrase: phrase})
	})
	return result{err: err}
}

func (d *desktop) say(ctx context.Context, text, lang string, send func(result) bool) result {
	if d.voice == nil {
		if len(models.Missing(d.modelsDir, "tts")) > 0 {
			return result{missingVoice: true}
		}
		var err error
		d.voice, err = sherpa.NewVoice(d.modelsDir, d.threads)
		if err != nil {
			return result{err: err}
		}
		send(result{status: "speaking..."})
	}
	return result{err: speak.Run(ctx, text, lang, d.voice.Say, func(ctx context.Context, samples []float32, rate int) error {
		return audio.Play(ctx, samples, rate)
	})}
}

func (d *desktop) collect() {
	for d.active != nil {
		select {
		case r, ok := <-d.active.results:
			if !ok {
				<-d.active.done
				d.active = nil
				d.done()
				d.start()
				return
			}
			if r.phrase != "" {
				oldText := d.text
				d.appendPhrase(r.phrase)
				start, end := d.editor.Selection()
				length := d.editor.Len()
				d.editor.SetCaret(length, length)
				d.editor.Insert(d.text[len(oldText):])
				if start != length || end != length {
					d.editor.SetCaret(start, end)
				}
			}
			switch {
			case r.err != nil:
				d.status = r.err.Error()
			case r.missingVoice:
				d.voiceMissing = true
			case r.phrase != "":
			case r.status == "":
				d.status = ""
			case d.mode != stopping:
				d.status = r.status
			}
		default:
			return
		}
	}
}

func (d *desktop) control(gtx layout.Context, click *widget.Clickable, button mode, label string, enabled bool) layout.Dimensions {
	if !enabled || d.mode == stopping {
		gtx = gtx.Disabled()
	}
	if enabled && click.Clicked(gtx) {
		stop, start := d.press(button)
		if stop != idle {
			d.status = "stopping..."
			d.active.cancel()
		}
		if start != idle {
			d.start()
		}
	}
	if d.mode == button {
		label = "Stop"
	}
	return material.Button(d.theme, click, label).Layout(gtx)
}

func (d *desktop) toolbar(gtx layout.Context) layout.Dimensions {
	gtx.Constraints.Min.X = 0
	row := layout.Flex{Alignment: layout.Middle}
	var items []layout.FlexChild
	for _, button := range []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return d.control(gtx, &d.record, recording, "Record", true)
		},
		material.Button(d.theme, &d.copy, "Copy").Layout,
		material.Button(d.theme, &d.clear, "Clear").Layout,
		func(gtx layout.Context) layout.Dimensions {
			return d.control(gtx, &d.speak, speaking, "Speak", !d.voiceMissing)
		},
	} {
		items = append(items, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, button)
		}))
	}
	var languages []layout.FlexChild
	for _, lang := range []string{"en", "de", "sl"} {
		languages = append(languages, layout.Rigid(material.RadioButton(d.theme, &d.language, lang, strings.ToUpper(lang)).Layout))
	}
	if gtx.Constraints.Max.X < gtx.Dp(unit.Dp(500)) {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return row.Layout(gtx, items...) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return row.Layout(gtx, languages...) }),
		)
	}
	return row.Layout(gtx, append(items, languages...)...)
}

func (d *desktop) frame(gtx layout.Context) {
	for {
		if _, ok := d.editor.Update(gtx); !ok {
			break
		}
	}
	d.text = d.editor.Text()
	d.language.Update(gtx)
	d.collect()
	if d.copy.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(d.text))})
	}
	if d.clear.Clicked(gtx) {
		d.editor.SetText("")
		d.text = ""
	}

	layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(d.toolbar),
			layout.Flexed(1, material.Editor(d.theme, &d.editor, "Dictate, type, or paste text here.").Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				status := d.status
				if d.voiceMissing {
					if status != "" {
						status += " · "
					}
					status += "run: skald fetch tts"
				}
				return material.Body2(d.theme, status).Layout(gtx)
			}),
		)
	})
}
