package chat

import (
	"context"
	"errors"
	"slices"
	"time"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"

	"dgopher/internal/redact"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/ui"
)

// modelList is the models an agent offers, as its command line lists
// them.
type modelList struct {
	loading bool
	models  []agent.Model
	err     string
}

// modelLists are each agent's models, read once, by the agent's name;
// read and written on the UI thread. modelsVer notifies reactive views
// when any list starts loading, finishes, or is forgotten.
var (
	modelLists = map[string]*modelList{}
	modelsVer  = ui.NewSignal[uint64](0)
)

func bumpModelsVer() { modelsVer.Set(modelsVer.Peek() + 1) }

// listed are the agent's models as read so far, without reading them:
// listing starts the agent's command line. Subscribes to modelsVer and
// t.provider.
func (t *Chat) listed() *modelList {
	_ = modelsVer.Get()
	if l := modelLists[t.provider.Get()]; l != nil {
		return l
	}
	return &modelList{}
}

func (t *Chat) listedPeek() *modelList {
	if l := modelLists[t.provider.Peek()]; l != nil {
		return l
	}
	return &modelList{}
}

// models are the agent's models, read when first asked, as the model
// menu opens or the session starts: loading until they come.
func (t *Chat) models() *modelList {
	name := t.provider.Peek()
	if l := modelLists[name]; l != nil {
		return l
	}
	info, err := t.agentFor(name)
	if err != nil {
		return &modelList{} // the agent may not run, to list them
	}
	l := &modelList{loading: true}
	modelLists[name] = l
	bumpModelsVer()
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, func() {
			l.loading = false
			bumpModelsVer()
		})
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		p, err := t.agentProvider(ctx, info)
		var models []agent.Model
		if err == nil {
			models, err = p.ListModels(ctx, agent.ListModelsOptions{})
		}
		if errors.Is(err, agent.ErrUnsupported) {
			err = nil // the agent lists none
		}
		if errors.Is(err, agent.ErrClosed) {
			// The list is every chat's: this chat closing, or starting over
			// with another agent, is no answer for the others.
			t.a.Post(func() {
				if modelLists[name] == l {
					forgetModels(name)
				}
			})
			return
		}
		t.a.Post(func() {
			l.loading, l.models = false, models
			if err != nil {
				l.err = redact.Secrets(err.Error())
			}
			bumpModelsVer()
		})
	}()
	return l
}

// forgetModels has the agent's models read again.
func forgetModels(provider string) {
	delete(modelLists, provider)
	bumpModelsVer()
}

// modelOf is the model of an ID among those listed, the default's for
// "", nil for none.
func (l *modelList) modelOf(id string) *agent.Model {
	for i, m := range l.models {
		if id == "" && m.IsDefault || id != "" && m.ID == id {
			return &l.models[i]
		}
	}
	return nil
}

// efforts are the efforts the chosen model takes, none when unknown.
func (t *Chat) efforts() []agent.Effort {
	if m := t.listed().modelOf(t.modelID.Get()); m != nil {
		return m.Efforts
	}
	return nil
}

func (t *Chat) effortsPeek() []agent.Effort {
	if m := t.listedPeek().modelOf(t.modelID.Peek()); m != nil {
		return m.Efforts
	}
	return nil
}

// modelLabel is the model the chat uses, as its header shows it.
func (t *Chat) modelLabel() string {
	id := t.modelID.Get()
	if id == "" {
		if m := t.model.Get(); m != "" {
			return m
		}
		return "Default model"
	}
	if m := t.listed().modelOf(id); m != nil && m.DisplayName != "" {
		return m.DisplayName
	}
	return id
}

// chooseModel has the chat use a model, "" for the agent's default, and
// an effort, from the next request on; the agent keeps both.
func (t *Chat) chooseModel(id string, effort agent.Effort) {
	curModel, curEffort := t.modelID.Peek(), t.effort.Peek()
	if id == curModel && effort == curEffort {
		return
	}
	if effort != "" && curModel != id {
		if m := t.listedPeek().modelOf(id); m != nil && !slices.Contains(m.Efforts, effort) {
			effort = "" // the model does not take it
		}
	}
	modelChanged, effortChanged := id != curModel, effort != curEffort
	t.modelID.Set(id)
	t.effort.Set(effort)
	provider := t.provider.Peek()
	s := t.a.Settings()
	s.ChatModels = setOrDelete(s.ChatModels, provider, id)
	s.ChatEfforts = setOrDelete(s.ChatEfforts, provider, string(effort))
	t.a.SaveSettings()
	sess, gen := t.sess, t.gen
	if sess == nil {
		return // the session starts with them
	}
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if modelChanged {
			err = sess.SetModel(ctx, id)
		}
		if err == nil && effortChanged {
			err = sess.SetEffort(ctx, effort)
		}
		if err != nil {
			t.a.Post(func() {
				if gen != t.gen || t.closed {
					return
				}
				t.addNotice("Not switched: "+redact.Secrets(err.Error())+". It takes effect when the chat starts over.", true)
			})
		}
	}()
}

func setOrDelete(m map[string]string, key, value string) map[string]string {
	if value == "" {
		delete(m, key)
		return m
	}
	if m == nil {
		m = map[string]string{}
	}
	m[key] = value
	return m
}
