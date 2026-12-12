package agent

import (
	"context"

	"github.com/theshield2594/thicket/internal/character"
	"github.com/theshield2594/thicket/internal/plugin"
	"github.com/theshield2594/thicket/internal/store"
)

// plugins returns the known plugins.
func (e *Engine) plugins() *plugin.Registry {
	if e.Plugins != nil {
		return e.Plugins
	}
	return plugin.Builtin()
}

// --- shared memory ---

// seesFamilyMemory: a sprig of the family tier sees shared memory.
func (e *Engine) seesFamilyMemory(t *turn) bool {
	return t.char.Tier() == character.TierFamily && !t.user.IsKid()
}

// writesFamilyMemory: the same sprigs may write it.
func (e *Engine) writesFamilyMemory(t *turn) bool {
	return e.seesFamilyMemory(t)
}

// memoriesFor is what a sprig may see in this turn: the person's private
// memories, plus shared memory when the sprig's tier allows it.
func (e *Engine) memoriesFor(ctx context.Context, t *turn) ([]store.Memory, error) {
	mems, err := e.DB.VisibleMemories(ctx, t.user.ID, t.char.ID)
	if err != nil || !e.seesFamilyMemory(t) {
		return mems, err
	}
	fam, err := e.DB.FamilyMemories(ctx, t.char.ID)
	if err != nil {
		return nil, err
	}
	return append(mems, fam...), nil
}
