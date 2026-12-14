package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
)

// sweepImages removes the kept images of conversations that retention has
// deleted. Messages are only ever removed wholesale with their
// conversation, so one check per conversation covers every image message
// (Engine.keepImages lays them out under images/<conversation>/<message>).
// Best effort: a failure leaves the folder for the next sweep.
func (a *App) sweepImages(ctx context.Context) {
	root := filepath.Join(a.Cfg.DataDir, "images")
	convDirs, err := os.ReadDir(root)
	if err != nil {
		return // none kept yet, or the data dir is off
	}
	for _, dir := range convDirs {
		if !dir.IsDir() {
			continue
		}
		id, err := strconv.ParseInt(dir.Name(), 10, 64)
		if err != nil {
			continue // not one of ours; leave it alone
		}
		ok, err := a.DB.ConversationExists(ctx, id)
		if err != nil || ok {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, dir.Name())); err != nil {
			a.Log.Warn("couldn't remove kept images of a deleted conversation", "conversation", id, "err", err)
		} else {
			a.Log.Info("kept images of a deleted conversation removed", "conversation", id)
		}
	}
}
