---
name: Thicket
description: A self-hosted homelab bot's web app, built as a black instrument panel with one live field of type marks.
colors:
  ground-black: "#000000"
  panel-black: "#0c0c0c"
  well-black: "#181818"
  code-black: "#141414"
  ink-white: "#f4f4f4"
  ink-grey: "#c2c2c2"
  label-grey: "#8f8f8f"
  field-rule-grey: "#6e6e6e"
  hairline: "rgba(255, 255, 255, 0.13)"
  hairline-strong: "rgba(255, 255, 255, 0.28)"
  ink-wash: "rgba(255, 255, 255, 0.08)"
  mark-white: "#ffffff"
  state-ok: "#3ddc84"
  state-warn: "#f5b83d"
  state-error: "#ff6363"
  paper-white: "#ffffff"
  paper-grey: "#f3f3f3"
  paper-well: "#e8e8e8"
  paper-code: "#ececec"
  ink-black: "#0a0a0a"
  paper-ink-grey: "#3b3b3b"
  paper-label-grey: "#666666"
  paper-field-rule: "#8a8a8a"
  paper-hairline: "rgba(0, 0, 0, 0.13)"
  paper-hairline-strong: "rgba(0, 0, 0, 0.3)"
  paper-state-ok: "#0b7a3f"
  paper-state-warn: "#8a5800"
  paper-state-error: "#c41f2b"
typography:
  display:
    fontFamily: "Host Grotesk, ui-sans-serif, system-ui, sans-serif"
    fontSize: "clamp(88px, 15vh, 156px)"
    fontWeight: 500
    lineHeight: 0.9
    letterSpacing: "-0.045em"
  headline:
    fontFamily: "Host Grotesk, ui-sans-serif, system-ui, sans-serif"
    fontSize: "clamp(32px, 3.6vw, 48px)"
    fontWeight: 600
    lineHeight: 1.05
    letterSpacing: "-0.035em"
  title:
    fontFamily: "Host Grotesk, ui-sans-serif, system-ui, sans-serif"
    fontSize: "15.5px"
    fontWeight: 600
    lineHeight: 1.5
    letterSpacing: "-0.01em"
  body:
    fontFamily: "Host Grotesk, ui-sans-serif, system-ui, sans-serif"
    fontSize: "14.5px"
    fontWeight: 400
    lineHeight: 1.5
    letterSpacing: "0em"
  body-strong:
    fontFamily: "Host Grotesk, ui-sans-serif, system-ui, sans-serif"
    fontSize: "14.5px"
    fontWeight: 560
    lineHeight: 1.5
    letterSpacing: "0em"
  label:
    fontFamily: "Azeret Mono, ui-monospace, SF Mono, Menlo, monospace"
    fontSize: "12px"
    fontWeight: 500
    lineHeight: 1
    letterSpacing: "0em"
    fontFeature: "\"tnum\""
  figure:
    fontFamily: "Azeret Mono, ui-monospace, SF Mono, Menlo, monospace"
    fontSize: "22px"
    fontWeight: 600
    lineHeight: 1
    letterSpacing: "-0.02em"
    fontFeature: "\"tnum\""
  code:
    fontFamily: "Azeret Mono, ui-monospace, SF Mono, Menlo, monospace"
    fontSize: "12.5px"
    fontWeight: 400
    lineHeight: 1.55
    letterSpacing: "0em"
    fontFeature: "\"tnum\""
rounded:
  r-sm: "6px"
  r-md: "8px"
  r-lg: "10px"
  r-xl: "12px"
  avatar: "22%"
  pill: "999px"
spacing:
  hair: "2px"
  xs: "6px"
  sm: "8px"
  md: "12px"
  lg: "20px"
  xl: "28px"
  sidebar-w: "300px"
  details-w: "336px"
components:
  button-primary:
    backgroundColor: "{colors.ink-white}"
    textColor: "{colors.ground-black}"
    typography: "{typography.body-strong}"
    rounded: "{rounded.pill}"
    padding: "0 20px"
    height: "44px"
  button-secondary:
    backgroundColor: "transparent"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.pill}"
    padding: "0 20px"
    height: "44px"
  chip:
    backgroundColor: "transparent"
    textColor: "{colors.ink-grey}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "32px"
  chip-primary:
    backgroundColor: "{colors.ink-white}"
    textColor: "{colors.ground-black}"
    typography: "{typography.body-strong}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "32px"
  pill:
    backgroundColor: "transparent"
    textColor: "{colors.ink-grey}"
    typography: "{typography.label}"
    rounded: "{rounded.pill}"
    padding: "0 10px"
    height: "24px"
  send-button:
    backgroundColor: "{colors.ink-white}"
    textColor: "{colors.ground-black}"
    rounded: "{rounded.r-md}"
    size: "38px"
  input:
    backgroundColor: "{colors.panel-black}"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.r-md}"
    padding: "0 12px"
    height: "44px"
  composer:
    backgroundColor: "{colors.panel-black}"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.r-xl}"
    padding: "6px 6px 6px 16px"
  bubble-bot:
    backgroundColor: "{colors.panel-black}"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.r-lg}"
    padding: "10px 14px"
  bubble-user:
    backgroundColor: "{colors.ink-white}"
    textColor: "{colors.ground-black}"
    rounded: "{rounded.r-lg}"
    padding: "10px 14px"
  list-row:
    backgroundColor: "transparent"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.r-md}"
    padding: "8px 10px"
  list-row-hover:
    backgroundColor: "{colors.well-black}"
  list-row-active:
    backgroundColor: "{colors.ink-wash}"
  avatar:
    backgroundColor: "{colors.well-black}"
    textColor: "{colors.ink-white}"
    rounded: "{rounded.avatar}"
    size: "40px"
---

# Design System: Thicket

## Overview

**Creative North Star: "The Instrument Panel"**

Thicket is a black instrument panel that sits on a second monitor beside the rack. White ink on a pure black ground, four grey steps between them, and nothing that pretends to be a physical card. Structure comes from 1px hairlines; emphasis comes from inverting ink and ground (a white user bubble, a white primary button), never from a hue. The light theme is the same panel printed on paper: white ground, black ink, the same rules.

The panel has exactly one live surface: a field of ASCII type marks on a 10 by 14 px cell grid, drawn to canvas. It is Patch's pulse. At rest it drifts slowly and thinly; while Patch is working it thickens and speeds up, filling the band under the chat head and the strip in the sidebar from sparse to dense. Everything else on screen holds still so that this one surface reads as the state of the bot.

Two typefaces carry the whole interface. Host Grotesk sets UI and display, large and tight where it speaks (the home greeting, Patch's name set vertically along the field rail). Azeret Mono sets everything that is data or machine voice: times, counts, figures, code, logs, status pills and metadata rows. The system rejects the default chat-app look: no glass cards, no gradient orbs, no blue accent.

**Key Characteristics:**
- Pure black ground (light: pure white), one ink, four grey steps.
- Hairline 1px rules instead of shadows or filled cards.
- Colour appears only as state: green ok, amber warn, red error.
- Outlined pills for tags, status and secondary actions; solid ink for the one primary action.
- Mono for data and labels, grotesk for words.
- One live surface, the mark field; every other surface is still.

## Colors

A monochrome panel: black ground, white ink, four greys, and three state hues that only ever report something real.

### Primary
- **Ink White** (#f4f4f4): All primary text, and the inverted fill for the single primary action on a surface (send, primary button, primary chip, user bubble, selected segment, switch track). It is the accent; there is no other.
- **Ground Black** (#000000): Page, sidebar, panes, sheets and cards share one ground. Also the text colour on ink-filled controls.

### Neutral
- **Panel Black** (#0c0c0c): Input wells (search, composer, fields) and Patch's chat bubble. The only raised tone, and it is raised by a rule, not a shadow.
- **Well Black** (#181818): Hover fill on rows, icon buttons and tools; avatar fill; meter track.
- **Code Black** (#141414): Inline code and code blocks.
- **Ink Grey** (#c2c2c2): Secondary text: descriptions, chip and pill labels, quiet household rows.
- **Label Grey** (#8f8f8f): Tertiary text: timestamps, placeholders, section labels, metadata keys.
- **Hairline** (rgba(255,255,255,0.13)) and **Hairline Strong** (rgba(255,255,255,0.28)): Every divider and outline. Hairline separates regions; Hairline Strong outlines interactive things (pills, chips, avatars, the active row).
- **Field Rule Grey** (#6e6e6e): The resting border on text inputs, solid so that input edges hold at least 3:1 against the ground.
- **Ink Wash** (rgba(255,255,255,0.08)): Fill for the selected row, pressed icon button and current settings tab.
- **Mark White** (#ffffff): The mark field's ink; drawn at 45 to 100% alpha by density.

### State
- **State OK** (#3ddc84): Live link, online dot on an avatar, a run that ran.
- **State Warn** (#f5b83d): Something needs the owner (missing model key, calendar warning). Used as a 6px square and as a 60% border on the actionable pill.
- **State Error** (#ff6363): Failed sends, failed runs, invalid fields, recording, destructive chips.

### Light theme (paper)
The light theme inverts rather than re-themes: **Paper White** (#ffffff) ground, **Ink Black** (#0a0a0a) ink, **Paper Grey** (#f3f3f3) wells and bot bubble, **Paper Well** (#e8e8e8) hover, **Paper Code** (#ececec), **Paper Ink Grey** (#3b3b3b), **Paper Label Grey** (#666666), **Paper Field Rule** (#8a8a8a), hairlines at rgba(0,0,0,0.13) and rgba(0,0,0,0.3). State hues darken for paper: OK #0b7a3f, Warn #8a5800, Error #c41f2b. It applies under `data-theme="light"` or `prefers-color-scheme: light` unless the user forced dark.

### Named Rules
**The State-Only Colour Rule.** A hue on screen means the lab or the app is in a state: ok, warn or error. If a coloured element does not report a state, it is wrong. Avatar images are greyscaled (`grayscale(1) contrast(1.08)`) for the same reason.

**The Single Ink Rule.** The accent token equals the text token. Emphasis is made by inverting ink and ground (ink-filled control, ink-filled user bubble), never by introducing a brand hue.

## Typography

**Display and UI font:** Host Grotesk (variable 300 to 800, self-hosted woff2), falling back to ui-sans-serif and system-ui. Tight negative tracking at large sizes gives the poster weight; at UI sizes it stays neutral.

**Data and label font:** Azeret Mono (variable 300 to 800, self-hosted woff2), falling back to ui-monospace. It is the machine's voice: every time, count, figure, path, code block, status pill, key in a metadata row and the mark field's own glyphs. Numerals are tabular wherever they appear.

### Hierarchy
- **Display** (500, clamp(88px, 15vh, 156px), line-height 0.9, -0.045em): Patch's name set vertically along the home field rail. One per screen, home only.
- **Headline** (600, clamp(32px, 3.6vw, 48px), line-height 1.05, -0.035em, balanced wrap): The home greeting. Smaller relatives use the same weight and tight tracking: sign-in title 28px/-0.03em, empty-chat title 24px/-0.025em, settings heading 21px/-0.02em, profile name 20px/-0.02em, sheet title 19px/-0.02em.
- **Title** (600, 15 to 15.5px, -0.01em): Pane heads, section titles, the brand word, sprig names on cards.
- **Body** (400, 14.5px, line-height 1.5; 1.55 inside bubbles; 15px under 820px): Messages, descriptions, settings copy. Measures cap at 760px for the feed and composer, 640px or 84% for a bubble.
- **Body Strong** (560): Names in rows, labels, primary buttons. 560 is the house semibold for UI; 600 is reserved for titles.
- **Secondary text** (12 to 13.5px, Ink Grey or Label Grey): Row previews, hints, small descriptions.
- **Label** (Azeret Mono 500, 12px, line-height 1): Status pills, the work-state pill, metadata rows (12.5px), timestamps (11 to 11.5px), kbd hints (11px).
- **Figure** (Azeret Mono 500 to 600, 22px, -0.02em): The home clock, stat tiles, calendar day numbers.
- **Code** (Azeret Mono, 12.5px, line-height 1.55; inline 0.88em): Code blocks and inline code.

### Named Rules
**The Mono Is Data Rule.** If it is a number, a time, a path, a key, a status word or code, it is set in Azeret Mono. If it is a sentence or a name, it is set in Host Grotesk. Section labels ("Chat", "Rooms", "Household") are grotesk 12.5px Label Grey, sentence case, untracked.

## Layout

Desktop-first app shell at 100dvh with no page scroll; each region scrolls on its own.

- **Shell:** Sidebar (300px; 280px at or below 1280px) with a hairline right rule, then the main area. The details panel is 336px (300px at or below 1280px) on the right, hairline left rule.
- **Home:** A content column (max 820px, padding clamp(28px, 9vh, 96px) top, clamp(20px, 5%, 64px) sides) beside the field rail (clamp(300px, 30%, 440px)), so text never sits on the texture. The composer is pinned at the bottom of the column above a hairline. The rail hides at or below 1100px.
- **Chat:** Pane head (min-height 64px) over a 28px mark band, then the feed (max 760px, centred) and the composer (max 760px). Up to three panes sit side by side, split by hairlines; the focused pane gets a 2px ink underline on its head.
- **Settings:** A sheet (max 1000 by 720px) with a 236px section rail and one section shown at a time.
- **Breakpoints:** 1280px (narrower rails), 1100px (details become an overlay; field rail hides), 820px (single column: sidebar is home, a chat replaces it; body 15px), 720px (settings goes full-screen with a horizontal tab strip).
- **Rhythm:** Small, tight steps: 2px between list rows, 6 to 8px inside groups, 10 to 12px around controls, 14 to 20px padding inside regions, 28px between settings groups, 44px under the home hero. The mark field's 10 by 14px cell is the texture's grid, not a layout grid.

## Elevation & Depth

Flat. There are no drop shadows anywhere; depth comes from hairline rules and the one-step tonal wells (Panel Black inputs on Black ground). Sheets sit over a scrim (rgba(0,0,0,0.72); paper rgba(255,255,255,0.7)) with a Hairline Strong border, not a shadow.

**Shadow Vocabulary** (box-shadow is used only as a drawing tool for rings and inner rules):
- **Focus ring** (`0 0 0 2px var(--bg), 0 0 0 4px var(--text)`): Every `:focus-visible`.
- **Inner outline** (`inset 0 0 0 1px var(--line-strong)`): Active row, pressed icon button, current settings tab.
- **Focused pane rule** (`inset 0 -2px 0 var(--text)`): The focused pane head when panes are split.
- **Ground gap** (`0 0 0 2px var(--bg)`): Separates overlapping avatars in a cluster.

### Named Rules
**The Hairline Rule.** Regions are separated by a 1px rule at 13% ink; interactive outlines are 1px at 28% ink and go to full ink on hover or selection. A surface never lifts off the page.

**The One Live Surface Rule.** Motion and texture belong to the mark field alone: canvas, marks ` .·:-=+*#` in Azeret Mono 500 11px on a 10 by 14px cell, density driven by noise and by Patch's working state (4 fps idle, up to 12 fps working; still under reduced motion). It appears in exactly five shapes: the home rail (limb), the sidebar host strip (band), the 28px band under a chat head (band), the sign-in card head (limb, 132px) and the empty-chat and profile glyph (disc, 96 by 84px). Labels laid over the field sit on a solid ground plate (the clock and work-state pill have `background: var(--bg)`; the field's metadata rows sit on a ground panel with a strong top rule).

## Shapes

Small, consistent radii and true pills; no sharp-cornered cards and no large soft blobs.

- **Gently rounded** controls and wells: 6px (small buttons, row split button), 8px (rows, inputs, icon buttons, code blocks, toasts), 10px (bubbles, cards, the host strip), 12px (composer, sheets, sign-in card, settings dialog).
- **Pills** (999px): status pills, chips, tags (11px radius), buttons, segmented control, switch track, load-more.
- **Avatars:** a softened square (22% radius) with a 1px Hairline Strong border and a single initial; the same squircle holds view marks, provider icons and detail icons.
- **Square signals:** status markers are hard squares, not dots: 6px squares in pills, 8px unread square, the avatar online marker, calendar dots, the 10 by 14px brand mark (one field cell) and the boot indicator, and the 5 by 7px typing marks that blink in steps. The switch thumb is the one round mark.
- Icons are 18px line icons (stroke 1.6, round caps), inline SVG, currentColor.

## Components

### Buttons
Ink-filled for the one primary action, outlined for the rest.
- **Primary** (`.btn`): 44px pill, Ink White fill, Ground text, weight 560, full width in forms. Hover mixes 14% ground into the ink; active scales to 0.985; disabled 50% opacity.
- **Secondary** (`.btn.secondary`): transparent, 1px Hairline Strong border, ink text; hover takes the border to full ink.
- **Send** (`.send`): 38px square at 8px radius, ink fill; active scales to 0.95; disabled 30% opacity.
- **Icon button** (`.icon-btn`, `.tool`): 34px, Ink Grey or Label Grey glyph, Well Black on hover; pressed state is Ink Wash plus inner outline.

### Chips, pills and tags
- **Chip** (`.chip`): 32px outlined pill, 13px Ink Grey; hover to ink text and border; primary chip is ink-filled; danger chip uses Error text. Toggle chips off are dashed and struck through.
- **Status pill** (`.pill`): 24px outlined pill, Azeret Mono 500 12px, with a 6px square that takes the state colour. An actionable pill (`button.pill.act`) gets a 60% Warn border.
- **Work-state pill** (`.work-state`): same anatomy; reads "watching" or "working"; when working, text and border go to full ink and the square blinks in two steps.
- **Tag** (`.tag`, `.badge`): 22px or 20px outlined pill; numeric tags and badges in mono.

### Inputs
- **Field** (`.field`): 44px, Panel Black well, 1px Field Rule Grey border, 16px text (prevents zoom on phones). Hover 50% ink border, focus full ink border plus ring, invalid Error border, disabled 50%.
- **Composer** (`.box`): 12px-radius Panel Black well with Field Rule Grey border; full ink border on focus-within; tools left, send right.
- **Search**: 38px well with a mono kbd hint.
- **Switch**: 40 by 24px outlined pill; on is ink-filled with a ground-coloured thumb.
- **Segmented** (`.seg`): outlined pill track; selected segment ink-filled.

### Navigation and lists
- **Row** (`.row`): 8px by 10px, 8px radius; name in Body Strong, mono time, Label Grey preview; hover Well Black; active Ink Wash plus inner outline; unread is an 8px ink square.
- **Quiet group**: household rows (rooms, calendar, memory) drop avatars, previews and times and set names in 400 Ink Grey 13.5px under a hairline.
- **Idea list** (`.idea`): hairline-ruled rows on the home with title left, Label Grey description right and a trailing arrow that nudges 2px on hover. No cards.

### Chat
- **Bot bubble**: Panel Black fill, 1px hairline, 10px radius, 10 by 14px padding. Pinned: ink border. Failed: Error border.
- **User bubble**: Ink White fill, Ground text, no border.
- **Stamp row**: mono 11px time plus 28px actions, revealed on hover or focus (always visible on touch).
- **Typing**: three 5 by 7px ink marks blinking in steps inside a bot bubble shape.

### Signature: the mark field rail
The home's right rail: the limb-shaped field fills it, a mono figure clock and the work-state pill sit on ground plates at the top, Patch's name runs vertically up the left edge in Display type, and a ground panel at the foot holds hairline-ruled metadata rows (mono key in Label Grey, value in ink): link, memories, last word.

### Avatars
22% squircle, Well Black fill, 1px Hairline Strong border, initial at 42% of size in weight 560; photos greyscaled. Online marker is a square of State OK with a 2px ground border.

## Do's and Don'ts

### Do:
- **Do** use Ink White (#f4f4f4) on Ground Black (#000000) and invert to Ink Black (#0a0a0a) on Paper White (#ffffff) in the light theme; take every colour from a custom property.
- **Do** separate regions with a 1px Hairline (13% ink) and outline interactive things with 1px Hairline Strong (28% ink), going to full ink on hover or selection.
- **Do** set times, counts, figures, code, status pills and metadata keys in Azeret Mono with tabular numerals.
- **Do** keep a single ink-filled primary action per surface (send, primary button, primary chip).
- **Do** use square markers (6px in pills, 8px unread) for status, coloured only by state.
- **Do** keep the mark field on its 10 by 14px cell with the ` .·:-=+*#` ramp, tie its density to Patch's working state, and hold it still under reduced motion.
- **Do** put any label that overlaps the mark field on a solid ground plate.
- **Do** keep household features (rooms, calendar, memory) as quiet text-only rows.

### Don't:
- **Don't** introduce a brand hue or a blue accent; colour outside ok, warn and error is wrong.
- **Don't** use drop shadows, glass, backdrop blur or decorative gradients; box-shadow is only for the focus ring and 1px or 2px inner rules.
- **Don't** wrap content in filled, shadowed cards; use hairline-ruled lists and outlines.
- **Don't** add a second animated or textured surface; the mark field is the only live surface.
- **Don't** set long text directly on the mark field; the home keeps the texture in its own rail.
- **Don't** use round status dots or coloured avatar backgrounds.
- **Don't** set display type in anything but Host Grotesk, or data in anything but Azeret Mono.
