---
version: 1
slug: "internal-web-static"
primary_target: "internal/web/static"
related_targets: []
---

# Surface brief: Thicket web app (internal/web/static)

Scope: the whole built-in web app (sign-in gate, sidebar, home, chat panes, details, views, settings). Mode: Operate.
Audience: one homelab owner at a desk beside the rack, the app open on a second monitor while they work.
Job: talk to Patch, the homelab bot; see at a glance whether the lab is fine; act on what Patch finds.
Proof: a working chat with Patch, a home that shows Patch's state, every existing feature still reachable.
Constraints: WCAG 2.2 AA; desktop-first, phone still works; multi-sprig, household and calendar features kept but visually quiet; no build step (plain CSS and JS); fonts self-hosted; strict CSP (self only).
Open decisions: none.

## Direction contract

THESIS: A black instrument panel whose one live surface is a field of ASCII marks that thickens when Patch is working. It refuses the default chat-app look of glass cards, gradient orbs and a blue accent.

OWN-WORLD: Pure black ground (#000) with white ink and four grey steps; the light theme inverts to white paper and black ink. Hairline 1px rules instead of cards with shadows; outlined pill tags and buttons; square avatars drawn as a single initial on a mark texture. Geist for UI and display, set large and tight on the home; Geist Mono only for times, counts, spend, code and logs. Colour appears only as state: green ok, amber warn, red error.

STORY: The owner opens the app, sees Patch's mark field and a large greeting, reads lab status in the sidebar foot, types into the composer, and watches the field thicken while Patch works, then reads the answer.

FIRST VIEWPORT: Desktop 1440x900. Left sidebar 300px of black with hairline right rule. Main: a full-height mark field behind a home column; Patch's name set vertically at 120px+ along the left edge of the field; greeting h1 at 44px; composer pinned at the bottom as the primary action; a mono metadata block (engine / model / cell) in the field's lower right.

FORM: Operate app shell with a texture signature; seed: none (pinned) "This design" (the user's retro-matrix poster) and "Web app (Recommended)".

FINISH: "unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance"
