package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/theshield2594/thicket/internal/store"
)

// SetRole changes someone's role (admin or member). Only
// admins may, nobody changes the owner's role, and it goes in the trail.
func (e *Engine) SetRole(ctx context.Context, by *store.User, userID int64, role string) error {
	if !by.IsAdmin() {
		return errors.New("only the owner or an admin can change roles")
	}
	if role != store.RoleAdmin && role != store.RoleMember {
		return errors.New("role must be admin or member")
	}
	u, err := e.DB.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Role == store.RoleOwner {
		return errors.New("the owner's role can't be changed")
	}
	if u.Role == role {
		return nil
	}
	if err := e.DB.SetUserRole(ctx, userID, role); err != nil {
		return err
	}
	name := u.Name
	if name == "" {
		name = fmt.Sprintf("user %d", u.ID)
	}
	e.addTrail(ctx, by.ID, "", store.TrailRole, fmt.Sprintf("%s: %s → %s", name, u.Role, role), "",
		&trailUndo{Type: "role", UserID: u.ID, Role: u.Role})
	e.logActivity(ctx, "info", "system", "", by.ID, fmt.Sprintf("%s's role changed to %s", name, role), "")
	return nil
}
