package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/connectwait"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// flowPrompt is what the server shows a connect: a message, as Warpgate's
// approval link, or questions, as an SSH server's keyboard-interactive
// round, which the connect waits on.
type flowPrompt struct {
	db.ConnectPrompt
	since   time.Time
	answers []string
	// reply takes the answers; nil for a message. Closed, it cancels.
	reply chan []string
	// again: the server asked again after an answer, as Warpgate does when
	// the browser approval was not seen.
	again bool
	bind  fieldBinder
}

// errPromptCancelled is a question the user cancelled.
var errPromptCancelled = errors.New("cancelled at the server's question")

// prompter is the db.AskFunc of a connect: show puts p on what shows the
// connect, and reports false when nothing does any more, as once it
// opened; a message then shows as a notification of the connection's,
// and a question fails the connect.
func (a *App) prompter(name string, show func(p *flowPrompt) bool) db.AskFunc {
	return func(ctx context.Context, cp db.ConnectPrompt) ([]string, error) {
		p := &flowPrompt{ConnectPrompt: cp, since: time.Now()}
		if len(cp.Questions) == 0 {
			a.Post(func() {
				p.since = a.Now()
				if show(p) {
					// Shown, it may wait on the user, as Warpgate's approval.
					connectwait.Lift(ctx)
					return
				}
				a.promptNotice(name, p)
			})
			return nil, nil
		}
		p.reply, p.answers = make(chan []string, 1), make([]string, len(cp.Questions))
		a.Post(func() {
			p.since = a.Now()
			if !show(p) {
				close(p.reply)
			}
		})
		select {
		case answers, ok := <-p.reply:
			if !ok {
				return nil, errPromptCancelled
			}
			return answers, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// connectPrompter is the db.AskFunc of a connect of cn: its prompts show
// on cn's flow, made again when it was hidden, while the connect runs.
func (a *App) connectPrompter(cn *connection.Conn) db.AskFunc {
	gen := cn.Generation
	return a.prompter(cn.Config.Name, func(p *flowPrompt) bool {
		if cn.Generation != gen || cn.Status != connection.StatusConnecting {
			return false
		}
		fl := a.flowOf(cn)
		if fl == nil {
			if plainMessage(p) {
				return false
			}
			fl = a.flowFor(cn, stepConnecting)
			fl.stage, fl.started = p.Stage, map[db.ConnectStage]time.Time{p.Stage: time.Now()}
		}
		return fl.showPrompt(p)
	})
}

// showPrompt puts p on fl, which then waits on its answer when it asks;
// it reports false when fl no longer connects.
func (fl *connectFlow) showPrompt(p *flowPrompt) bool {
	if fl.step != stepConnecting && fl.step != stepChallenge {
		return false
	}
	if p.reply == nil && fl.prompt != nil && fl.prompt.reply != nil {
		// A message while a question waits shows as a notification: the
		// question keeps its place.
		return false
	}
	if p.reply != nil {
		if fl.prompt != nil && fl.prompt.reply != nil {
			fl.cancelPrompt()
		}
		p.again = fl.answered != "" && fl.answered == p.Name+"\x00"+strings.Join(questionTexts(p), "\x00")
		fl.step = stepChallenge
	}
	fl.prompt = p
	fl.bump()
	return true
}

// answerPrompt sends fl's answers, and the connect goes on.
func (fl *connectFlow) answerPrompt() {
	p := fl.prompt
	if p == nil || p.reply == nil {
		return
	}
	p.reply <- p.answers
	fl.answered = p.Name + "\x00" + strings.Join(questionTexts(p), "\x00")
	fl.prompt, fl.step = nil, stepConnecting
	fl.bump()
}

// questionTexts are p's questions' texts.
func questionTexts(p *flowPrompt) []string {
	texts := make([]string, len(p.Questions))
	for i, q := range p.Questions {
		texts[i] = q.Text
	}
	return texts
}

// cancelPrompt cancels fl's question, which fails the connect.
func (fl *connectFlow) cancelPrompt() {
	if p := fl.prompt; p != nil && p.reply != nil {
		close(p.reply)
		fl.prompt = nil
	}
}

// promptNotice shows a message a connection's server sent once nothing
// showed its connect, as Warpgate's approval link for a new connection of
// an open pool: a notification, with the link to open. A plain message
// is dropped: a notification would say nothing.
func (a *App) promptNotice(name string, p *flowPrompt) {
	if plainMessage(p) {
		return
	}
	title := name + ": " + promptTitle(p)
	if u := widgets.FirstLink(p.Instruction); u != "" {
		a.Toast(title, "Open Page", func() { a.openLink(u) })
		return
	}
	a.Toast(title, "", nil)
}

// plainMessage reports whether p is a message with no title, link or
// Warpgate code, as a warning the server gives each new connection: shown
// only on a connect already showing, never opening one or a notification.
func plainMessage(p *flowPrompt) bool {
	return p.reply == nil && p.Name == "" && widgets.FirstLink(p.Instruction) == "" && warpgateCode(p.Instruction) == ""
}

// openLink opens u, a link a server sent, in the browser, when it is an
// http or https URL safe to open there.
func (a *App) openLink(u string) {
	if a.system.openURL != nil && safeHTTPURL(u) {
		a.system.openURL(u)
	}
}

func safeHTTPURL(u string) bool {
	if !ui.SafeToOpen(u) {
		return false
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return parsed.Hostname() != ""
	default:
		return false
	}
}

// promptTitle names what p asks, in a few words.
func promptTitle(p *flowPrompt) string {
	switch code := warpgateCode(p.Instruction); {
	case code == "WG001":
		return "Warpgate asks you to approve this connection"
	case code == "WG002":
		return "Waiting for an administrator to approve this session"
	case p.Name != "":
		return p.Name
	case len(p.Questions) > 0:
		return "The server asks"
	}
	return "The server says"
}

// warpgateCode is Warpgate's notice code that text, a notice, begins
// with, as WG001 for its approval link; "" for another's.
func warpgateCode(text string) string {
	switch {
	case strings.Contains(text, "Warpgate authentication: please open the following URL"):
		return "WG001"
	case strings.Contains(text, "Warpgate: waiting for an administrator"):
		return "WG002"
	}
	return ""
}

// promptAsk shows p under its hop: the server's words, its link to open
// or copy, and a field for each question. Submitting a field with Enter
// runs onSubmit.
func (a *App) promptAsk(fl *connectFlow, onSubmit func()) {
	p := fl.prompt
	box := askBox(func() {
		ui.Text(promptTitle(p)).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(600))
		if p.again {
			ui.Text("Not confirmed yet: try again.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning))
		}
		text, link, key := promptBody(p.Instruction)
		if text != "" {
			ui.Text(text).Style(widgets.FontSize(widgets.TextSmall)).Selectable()
		}
		if link != "" {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), style.Radius(widgets.RadiusSmall), style.Background(style.Palette.Background)).Children(func() {
				ui.Text(link).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Accent), style.SingleLine(true), style.Shrink(1)).TooltipTruncated()
				ui.Spacer()
				widgets.StatusButton("Copy").Key("copy-link").OnClick(func() {
					a.WriteClipboard(link)
				})
			})
		}
		if key != "" {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text("Security key:").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				ui.Text(key).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.FontWeight(600)).Selectable()
			})
		}
		for i, q := range p.Questions {
			label := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(q.Text), ":"))
			ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(500))
			in := ui.TextInput(bindValue(&p.bind, &p.answers[i], nil)).Password(!q.Echo).OnSubmit(func() {
				if onSubmit != nil {
					onSubmit()
				}
			}).Key(fmt.Sprintf("prompt-%p-%d", p, i)).Label(label)
			if i == 0 {
				in.AutoFocus()
			}
		}
	})
	if p.again {
		box.Style(style.Background(widgets.TintNotice(style.Palette.Warning)))
	}
}

// keyPattern finds the security key Warpgate asks to compare.
var keyPattern = regexp.MustCompile(`(?i)security key:\s*(.+)$`)

// promptBody is what a prompt's instruction says, its link and the
// security key to compare taken out: Warpgate's notices say it in words
// of the app's.
func promptBody(instruction string) (text, link, key string) {
	link = widgets.FirstLink(instruction)
	var lines []string
	for _, line := range strings.Split(instruction, "\n") {
		if m := keyPattern.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			key = strings.TrimSpace(m[1])
			continue
		}
		if link != "" {
			line = strings.Replace(line, link, "", 1)
		}
		line = strings.TrimSpace(line)
		if line == "" || line == "DETAIL:" || line == "HINT:" {
			continue
		}
		lines = append(lines, line)
	}
	switch warpgateCode(instruction) {
	case "WG001":
		return "Open the page, check that it shows the security key below, and approve. DGopher connects once you have.", link, key
	case "WG002":
		return "Warpgate holds the connection until an administrator approves it.", "", ""
	}
	return strings.Join(lines, "\n"), link, key
}

// waitedText writes how long a connect has waited, as 0:42.
func waitedText(d time.Duration) string {
	s := int(max(d, 0).Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
