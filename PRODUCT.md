# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users
Homelabbers running Thicket on their own server. They mostly use the web
app (or the desktop app that wraps it) on a big screen while they tinker
with the lab: reading long replies, logs and code blocks, approving
restarts, setting up routines. Phone use (the installed PWA) is secondary:
alerts, quick checks and approvals.

## Product Purpose
Thicket is a self-hosted homelab bot. Its one character, Patch, watches the
person's Docker hosts, Proxmox VE and TrueNAS through the homelab plugin,
investigates problems as they start, helps fix them, and proactively
suggests improvements. Success: problems are caught and explained before
they become outages, fixes are understood, and the lab gets steadily
better.

## Positioning
Runs entirely on the person's own server (one Go binary, one SQLite file),
keeps the lab's keys in its own container, never acts without asking, and
remembers the lab and every incident across conversations.

## Operating Context
Used next to terminals, Proxmox/TrueNAS/Portainer UIs and compose files.
Talks also happen in Discord, Telegram or Matrix; the web app shows the
same chats plus memory, routines, approvals, settings and the dashboard.

## Capabilities and Constraints
- Web app: embedded static UI in `internal/web/static` (vanilla JS, no
  build step), served by the Go binary; installs as a PWA; light and dark.
- Chat with Patch: messages, attachments, voice messages, approvals with
  buttons, pins, "remember this", details panel (memories, routines, runs).
- Multi-sprig features still exist and must keep working (Everyone room,
  up to three chats side by side, households, kid sprig views), but Patch
  is the one focus; those stay reachable, not prominent.
- Settings dialog, memory screen, calendar, sign-in pages.

## Brand Commitments
- Name: Thicket. The bot: Patch, an enthusiastic homelab tinkerer.
- Binding visual reference (user-supplied, 2026-12): a black-and-white
  "retro matrix" poster: ASCII-mark dithered texture in a 10 × 14 px cell
  grid, oversized sans display type, small monospace metadata labels,
  outlined pill tags, pure black ground. Use the style, never the
  reference's own artwork or brand.

## Evidence on Hand
No screenshots, testimonials or metrics. Do not invent any.

## Product Principles
- Patch first: the conversation with the bot is the product.
- Show the real state; never decorate over information.
- Nothing changes without the person's OK, and the UI makes that obvious.
- Self-hosted and private by default.

## Accessibility & Inclusion
WCAG 2.2 AA: contrast, readable sizes (poster-scale micro labels are
scaled up), full keyboard use, visible focus, reduced motion respected.
