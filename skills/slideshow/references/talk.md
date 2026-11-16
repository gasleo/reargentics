# Talk mode (`--talk`)

This skill's default deck is meant for someone to open alone in the browser and understand the topic by reading it. Talk mode is the opposite: the screen explains nothing, **the explanation is given by the person who is speaking**. The screen only holds the thread, marks where we are and shows what cannot be said with words.

That inversion decides everything else. If the screen has to be readable on its own, it needs paragraphs; if someone is narrating, the paragraphs compete with the voice and always win, because people read faster than you speak. That is why in this mode the visible text collapses down to the headline and the real content moves to the speaker notes.

Use it when the deck will be **projected and narrated**: a talk, a demo to the business, a project defense, an in-person onboarding. Do not use it for a deck sent by link that nobody will accompany: without a narrator only a skeleton remains.

## How it is written

**One idea per screen, and the screen says it in a headline.** Not "Long-term persistence: alternatives evaluated and selection criteria", but "Long-term persistence" on top and one line below. If you need a second sentence for it to be understood, that sentence goes to the notes or is another screen.

**The step is the unit, not the slide.** The reference deck has 41 pages for about fifteen ideas: each step adds one element and everything before stays still. Nobody sees a full screen at once; they see it being assembled while the speaker assembles it. A slide with three columns of parallel ideas is shown in three steps, not one, and the speaker has three moments to talk instead of one where the audience has already read all three and stopped listening.

**The visible text is the title of what you are going to say, not the summary.** Twelve words per screen is a lot. The test: if someone who hears nothing can reconstruct the argument by reading the screens, there is too much text for a talk — and you took the work away from the speaker.

**What you were going to write goes to `<aside class="notes">`.** There, write in prose: the concrete example, the number with its source, the anecdote, the question they always ask and how it is answered. It is seen with the `N` key and is not projected. A deck in this mode without notes is not finished: it is empty.

**Sections are the visible structure.** A screen with the section name alone and centered, and from there that name stays pinned in the corner for the length of the section. That is what tells the audience where they stand, and it replaces the "Agenda" slide this mode does not use.

## The arc

The reference deck follows this order, and it works because each stretch answers a question the audience already asked itself:

1. **What this is**, in one sentence. Name, what it does, for whom.
2. **What it decided not to do.** Here goes the negation mark: the limits the project chose, one per column, with the cross over them. It is the stretch that generates trust fastest, because it shows judgment instead of features.
3. **The mechanism**, split into sections. Each section opens with its title screen and inside walks through one thing: a diagram, a map, a real screen of the product.
4. **Where it breaks**, if there is something honest to say.
5. **Cumulative conclusions**: one per step, on the same screen, until all three are together.
6. **A single sentence**, big and centered, which is what you want them to remember.

It is not a form. If stretch 4 has nothing real inside, it is dropped; a "risks" screen with invented risks shows from the last row.

## The pieces

It is built on the same `assets/deck-template.html` as always. The mode is activated by pasting `assets/talk-overlay.html` **whole at the end of the file** and adding the attribute to the container:

```html
<div class="deck" id="deck" data-mode="talk" data-rail="Topic · Team">
```

`data-rail` is the small context line that stays pinned on top. It is optional; it helps when the talk is part of something bigger (a course, a cycle, a project) and it is worth showing which.

All the template's machinery stays the same: keyboard, swipe, index, hash deep-link, progress bar, light/dark color tokens. The overlay only adds.

### Section with morph

```html
<section class="slide" data-layout="section" data-title="Section: The walkthrough">
  <h1>The walkthrough</h1>
</section>

<section class="slide" data-section="The walkthrough" data-title="One file">
  ...
</section>
```

The giant centered title shrinks and travels to the top-left corner, and stays pinned there for every slide that carries that same `data-section`. It leaves a trail that fades. The text of the `<h1>` and of `data-section` must match exactly, or there is no morph: only the title appears.

### Negation mark

```html
<span class="nope"><span class="mi">swap_horiz</span></span>
<h3>Does not transform</h3>
<p>The file comes in and goes out the same.</p>
```

`.nope` draws a cross in `--status-error` over whatever it wraps — an icon, an SVG, a screenshot — and traces it in two beats when entering the slide. The cross takes its scale from the `.nope` itself: inside a `.card` the mode already sizes it, and anywhere else you set it with `class="nope lg"` or with your own `font-size`. It is for the "what it decided not to do" stretch. Three per deck at most: the fourth no longer negates anything, it decorates.

### Icons

No emoji. The emoji is drawn by the operating system, so it changes shape and color between Windows, Mac and the room's projector, and drags in its own palette — which is never the deck's. The template loads **Material Symbols Rounded** from Google Fonts, which is the only icon family the Artifact CSP lets through, and it is monochrome: it takes the token's color, so it adapts by itself to dark mode.

The icon name **is the span's text** (a ligature of the font):

```html
<span class="mi">database</span>                       <!-- accent, size of the context -->
<span class="mi xl">account_tree</span>                <!-- large, for a single idea -->
<span class="mi thin">schema</span>                    <!-- outline instead of filled -->
<span class="mi inline" data-status="error">cancel</span> Failed
```

By default they come filled and in `--accent`, which is what resembles the flat icons of the reference deck. `data-status` paints them with the semantic palette; as always, color does not inform alone — the word travels beside it.

If the font fails to load, the icons **hide** instead of showing the bare word ("settings"), and the `.nope` cross is not drawn either. That is why icons are decorative by contract: if removing the icon from a screen leaves it meaningless, that was not an icon, it was the content, and it goes as a diagram.

A vocabulary already verified against the font — invented names do not fail silently, they show as the written word, so stay within this list or confirm at [fonts.google.com/icons](https://fonts.google.com/icons):

| For | Names |
| --- | --- |
| Data and storage | `database` `storage` `table_chart` `data_object` `data_array` `schema` `folder` `description` |
| Services and network | `api` `dns` `lan` `hub` `cloud` `cloud_upload` `cloud_download` `device_hub` `settings_ethernet` |
| Flow and process | `route` `alt_route` `fork_right` `merge` `call_split` `swap_horiz` `sync_alt` `compare_arrows` `conversion_path` `polyline` |
| Queue, time, retry | `queue` `schedule` `timer` `hourglass_empty` `history` `cached` `autorenew` `published_with_changes` `pending` |
| Validation and state | `check_circle` `done_all` `cancel` `close` `block` `not_interested` `warning` `error` `priority_high` `rule` `fact_check` `checklist` |
| Code and diagnostics | `code` `terminal` `bug_report` `troubleshoot` `monitoring` `insights` `speed` `memory` `science` `experiment` |
| Security | `lock` `key` `vpn_key` `shield` `verified` `admin_panel_settings` `visibility` |
| Structure | `account_tree` `layers` `grid_view` `view_module` `dashboard` `view_timeline` `group_work` |
| Actions | `search` `manage_search` `filter_alt` `sort` `send` `inbox` `input` `output` `upload_file` `download` `refresh` `link` `content_copy` `delete` `build` `handyman` `tune` `settings` `extension` |
| People and project | `groups` `person` `flag` `map` `rocket_launch` `construction` `trending_up` `bar_chart` `calendar_month` |

### Real screenshots

The reference deck uses more product screenshots than icons, and rightly so: a real screen of the system you are talking about convinces more than any icon, because it is the system. When you have the screenshot, it goes in.

```html
<figure class="shot">
  <img src="ingest-errors.png" alt="Errors screen with three rejected rows">
  <figcaption>What the operator sees when the validator rejects rows.</figcaption>
</figure>
```

The `src` cannot come from an external host: the CSP blocks everything except the two Google Fonts routes. Two ways do work — embed it as a `data:` URI inside the HTML, or publish it as an Artifact file with the tool's `files` parameter and reference it by relative path. The second is better as soon as the image has weight: a large `data:` URI inflates the HTML and counts against the page's 16MB limit.

Crop the screenshot to what is being shown. A full 1920px screen projected becomes a gray rectangle where nothing can be read, and the audience spends the explanation looking for where to look.

### Walkthrough of a diagram

The diagram is drawn whole and the focus moves. Each part carries `data-walk="N"`; the parts that are not the current step dim, the ones already seen stay half-lit, and below only the caption of the step appears. Each step consumes one deck arrow, with no need to put `.frag`.

```html
<div class="walk">
  <svg viewBox="0 0 720 150">
    <g data-walk="1">…</g>
    <g data-walk="2">…</g>
    <g data-walk="3">…</g>
  </svg>
  <div class="walk-captions">
    <p class="walk-caption" data-walk="1" data-label="STEP 1">The provider drops the file. Nobody is notified.</p>
    <p class="walk-caption" data-walk="2" data-label="STEP 2">The validator rejects rows, not files.</p>
    <p class="walk-caption" data-walk="3" data-label="STEP 3">The queue is the only thing that survives a restart.</p>
  </div>
</div>
```

This is different from building the diagram with `.frag`. With `.frag` the diagram is built from nothing and at step 1 the complete shape is not yet visible; with `.walk` it is seen whole from the start and what changes is where you are looking. To explain a path — a request, a piece of data, an order — `.walk` teaches more, because the audience sees the road and the point at the same time. Use `.frag` when the order of appearance **is** the content (an architecture that grew in stages, for example).

A `.walk` keeps the steps of its slide: do not mix loose `.frag` in the same slide.

### Component map

A screen with all the pieces of the system, which the speaker touches live according to what they are asked. When one is chosen, it lights up, its dependencies light up, the rest dims, the wires touching it are marked and the panel beside it says what it does.

```html
<div class="cmap">
  <div class="cmap-grid" style="--cmap-cols:3">
    <button class="cmap-node" data-node="valid" data-deps="queue errors" data-status="success">
      Validator<small>3</small>
    </button>
    …
  </div>
  <div class="cmap-panel">
    <p class="cmap-hint">Touch a component to see what it depends on.</p>
    <div class="cmap-detail" data-node="valid">
      <h3>Validator</h3><p>Splits the file into rows and discards the invalid ones.</p>
    </div>
    …
  </div>
</div>
```

`data-deps` are the ids of the components it depends on, separated by spaces; from there come the wires, which are drawn by themselves and recalculated when the size changes. `data-status` accepts the semantic states (`process`, `success`, `error`, `warning`, `neutral`) and paints the dot in the corner — use it only if the state says something real about the component, not to color.

It is driven with the mouse or with the keys `1`–`9` in the order the nodes are in (hence the `<small>` with the number: it is the help for the presenter). `Esc` clears the selection. The arrows keep moving between slides, so you can talk over the map without fear of advancing by accident.

A map of more than nine nodes can no longer be read projected and cannot be driven from the keyboard. If the system has twenty pieces, show the ones that matter for this talk.

### Closing

```html
<div class="callout"><p>The queue is the system</p></div>
```

In talk mode the callout loses the box and only the sentence remains, big and centered. One per deck.

For the final thank-you, `class="letters"` on the `<h1>` reveals it letter by letter. It is the only purely decorative thing in the mode and only makes sense on the last screen.

## Palette

The template loads Inter and Material Symbols from Google Fonts, which are the only external requests the Artifact CSP allows (`fonts.googleapis.com` for the stylesheet, `fonts.gstatic.com` for the files). If they do not load, the system fallback stacks hold the text and the icons hide; the deck stays legible, not broken.

The mode **brings no palette of its own**: it uses the same tokens as the template, which come with the neutral default (or the active profile's palette if its AGENTS.md names one). The reference deck is violet because that is the identity of that project, not because the method asks for it. If the talk is about something with its own identity, change `--accent` and its dark pair in `:root` before writing the first screen.

## What not to do

- **Paragraphs.** If there is something on the screen that looks like a paragraph, the mode is being misused. It goes to the notes.
- **One slide per idea with everything together.** If the screen appears complete, it is read whole in two seconds and the rest of what you say is redundant. Split it into steps.
- **Multi-level bullets.** There is no level two that can be read from the back of a room.
- **Using `.walk` for a list.** The moving focus teaches when there is a topology underneath: a path, a graph, a floor plan. Over three bullets it is a list looking at itself.
- **A decorative component map.** If nobody is going to touch it, it is not a map: it is a diagram, and for that there is `.walk` or a still SVG.
- **Emoji as an icon.** It changes its drawing on every operating system and brings its own palette. Use `.mi`.
- **A row of small icons.** The icon in this mode is large and there is one per column. Six 24px icons on a projected screen nobody sees.
- **An icon when you have the screenshot.** The real screen of the product always wins.
- **Writing the deck without having written the notes.** It is the central error of the mode: six-word screens and no idea underneath. Write first what you are going to say; the headline comes from there.
