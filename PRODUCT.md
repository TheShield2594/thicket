# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users
Homelabbers running Thicket on their own server. They keep the web app
(or the desktop app that wraps it) open on a big screen while they tinker
with the lab, like a call with Patch: glancing at Patch's state and the
issue count, talking or typing, reading replies, logs and code blocks. Phone use (the installed PWA) is secondary:
alerts, quick checks and approvals.

## Product Purpose
Thicket is a self-hosted homelab bot. Its one character, Patch, watches the
person's Docker hosts, Portainer, Proxmox VE and TrueNAS through the
homelab plugin, investigates problems as they start, brings back what fell
over on its own (and says so on Discord), helps with the real fix, and
proactively suggests improvements. Success: problems are caught and explained before
they become outages, fixes are understood, and the lab gets steadily
better.

## Positioning
Runs entirely on the person's own server (one Go binary, one SQLite file),
keeps the lab's keys in its own container, only restarts and starts
things on its own (updates, restore drills and anything more ask), and remembers the lab and every incident across conversations.

## Operating Context
Used next to terminals, Proxmox/TrueNAS/Portainer UIs and compose files.
Talks also happen in Discord, Telegram or Matrix; the web app shows the
same chats plus memory, routines, approvals, settings and the dashboard.

## Capabilities and Constraints
- Web app: embedded static UI in `internal/web/static` (vanilla JS, no
  build step), served by the Go binary; installs as a PWA; light and dark.
- One bot only: no households, kid sprigs, calendar, Everyone room or
  other characters.
- The page is a call: Patch, a dithered sphere, centered on a black stage,
  with a composer and Chat/Lab/Routines/Memory/Settings controls below and
  one side panel (a bottom-of-stage panel on phones).
- Settings dialog and sign-in pages.

## Brand Commitments
- Name: Thicket. The bot: Patch, an enthusiastic homelab tinkerer.
- Binding visual reference (user-supplied, 2026-12): the "Graphite Plate"
  poster: Bayer 4×4 dithered white smoke on pure black, a huge vertical
  sans title, a bright/dim mono counter top left, an outlined mono pill top
  right, a mono metadata table at the bottom. ASCII rendering is offered
  as an alternative look. Use the style, never the
  reference's own artwork or brand.

## Evidence on Hand
No screenshots, testimonials or metrics. Do not invent any.

## Product Principles
- Patch first: the conversation with the bot is the product.
- Show the real state; never decorate over information.
- Patch only brings things back on their own (start, restart, redeploy) and always says so; everything else waits for the person's OK, and the UI makes that obvious.
- Self-hosted and private by default.

## Accessibility & Inclusion
WCAG 2.2 AA: contrast, readable sizes (poster-scale micro labels are
scaled up), full keyboard use, visible focus, reduced motion respected.
