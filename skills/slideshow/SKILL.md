---
name: slideshow
description: Generates an interactive presentation (an HTML deck published as an Artifact) that explains how a topic works, what its definitions mean, or what impact a technical analysis has, with slide navigation, manipulable demos and diagrams that reveal step by step. Accepts the `--talk` flag for a deck meant to be projected and narrated live, with guided walkthroughs over diagrams and component maps that are touched while speaking. Use it whenever the user invokes /slideshow, and also when they ask "build me a presentation", "explain X with slides", "a deck about X", "material for a talk / onboarding / training", "explain this visually and interactively"; or when they want to present the result of an analysis, a ticket, a security finding, a post-mortem, an RFC or a migration proposal to a team or to someone who decides — even if they do not use the word "presentation".
---

# Slideshow

Turns a topic into a single-page interactive presentation, published as an Artifact. The goal is not to decorate bullets: it is that someone who knows nothing about the topic **understands the mechanism** after going through it, and can touch the parts that are better understood by moving them than by reading them.

## What you receive and what you deliver

The input is a topic, sometimes with context (audience, duration, reference material, repo files). The output is **a published Artifact**, with its link, plus a summary of three or four lines in the chat: what the deck covers and what can be touched.

## Flow

### 1. Framing (quick, not an interrogation)

Two things really change the deck: **who is going to see it** and **what they have to be able to do afterwards**. If the request does not make them clear and the possible readings lead to very different decks — "OAuth for the support team" is not "OAuth for the people who will implement it" — ask that and nothing else, in one short question. If the request is enough, do not ask: assume the reasonable thing, say so in one line when delivering, and build.

If the topic lives in the repo or in files the user mentions, **read them before writing the script**. A deck on "how our ingestion pipeline works" that invents the names of the steps is worse than no deck.

The deck's language is the language of the user's request.

### 2. Script before HTML

First write the list of slides in your head (or in the chat if the topic is big): the title of each and the single idea it holds. A deck of 8 to 14 slides is normal; fewer than 6 is usually a document in disguise and more than 20 is abandoned halfway.

The shape that almost always works to explain how something works:

1. **The problem** that exists when this does not exist. Without it, the rest is trivia.
2. **The central idea** in one sentence, before any detail.
3. **The mechanism**, in 3 to 6 slides, following the real path of something concrete (a request, a piece of data, a customer's order) instead of listing components.
4. **The demo**: the point where touching a parameter teaches more than a paragraph.
5. **Where it breaks**: limits, common mistakes, what happens when it fails. This part separates understanding from having read.
6. **What to do with this**: the concrete next step for whoever is watching.

For definitions and glossaries the arc changes: group the terms by how they relate to each other (not alphabetically), and show each one against the one it gets confused with. A term is understood by its boundary, not by its definition.

And it changes completely when the source is an analysis document — a security finding, a post-mortem, an RFC, a migration, a ticket with an investigation inside: there the deck has to serve to decide and execute, not to understand. Read `references/technical-analysis.md` before building the script; it brings the prior step of extracting entities and relations, its own arc and the rule of not carrying credentials into the deck.

**The register is set by the material, not by taste.** A topic that only has to be shown and is simple calls for a classic deck: text, a chart, done — adding demos makes it worse. One that explains components and how they relate calls for the interactive register: diagrams that reveal step by step and parameters that can be touched. One that has to move a decision calls for the impact register: what breaks, how many it affects, how much it costs, in numbers. Most real decks mix the three, and that is fine: what does not work is choosing the register before knowing what you have to tell.

### How not to sound like AI

Generated decks have a recognizable air that ruins reading: everything sounds like a LinkedIn pitch instead of someone telling how something works. When the user says "it looks very AI", it is almost always a combination of these vices — avoid them by default, not as an exception.

- **The three-card grid on every slide.** It is the most telling pattern. It is the "three embellished bullets" an LLM picks when it has no shape. A 12-slide deck cannot have 8 with a `.cols` of three uniform cards. Alternate: a slide with one well-placed long paragraph, another with a table, another with a diagram that fills the screen, another with two asymmetric columns (main text + side card). The `.card` is justified when you have to **contrast parallel things**; for "here are three points" use a list or prose.
- **Cascading callouts.** One per deck is useful (the sentence that **really** matters). Three callouts in the same deck devalue each one, and four turn them into decoration. If you have many "important" things, none is.
- **Advertising phrases.** "Seven repos, one single Users." "Two phases, one result." "The house. The furniture." Those short, parallel constructions with a full stop are the tone in which an LLM closes a slide when it has no fact to put. Replace them with the long, exact, boring sentence: the one that says what happens. Editorial punch does not make up for lack of content; it reveals it.
- **Coach-style "explanatory" prose.** "Before we dive in, let's understand why this matters." "We are going to walk through the three pillars." Do not talk about the deck inside the deck. Start with what has to be said, in the language the team uses for the topic. If the team says "worker", do not say "asynchronous event consumer".
- **The 1-6 arc of the previous section applied as a ritual.** "Problem → central idea → mechanism → demo → where it breaks → what to do" is a **guide**, not a form. If the problem is obvious, start with the central idea. If there is no interesting place where it breaks, do not make a slide of invented doubts. An 8-slide deck with the full arc sounds like a template; an 8-slide deck with what there was to say sounds like someone who thought it through.
- **Emojis / kickers / uppercase by default on everything.** The `.kicker` works when the cover or an opening slide needs orientation. Putting a kicker on every slide (`CONTEXT`, `CENTRAL IDEA`, `RISKS`, `NEXT STEPS`) is telling. Same with `data-priority` and `data-status` on every card of a slide: use them where the color adds information, not as decoration.
- **A palette that is not the product's.** A deck about an internal product with the terracotta palette of a generic template screams "generated with AI". If the active profile documents a status palette (AGENTS.md names it), use it; otherwise use the neutral default in `assets/deck-template.html`. For the brand colors of the deck itself, change them in `:root` to the palette of the thing the deck is about before writing the first slide.
- **Round numbers and "Jane Doe" examples.** If you invent data to fill a demo, make it obvious that it is fake (names like "User 1", numbers like 42) or bring it from the real material. A `"name": "Jane Doe"` with 1247 shipments is exactly the level of invented detail that makes people distrust everything else.

Short rule: **if you remove a slide from the deck, does the rest lose something?** If the answer is no, that slide was filler and probably full of these vices. Remove it.

### Light mode and dark mode

The template starts in **light mode by default**; dark mode is activated with `data-theme="dark"` on `:root`, not by `prefers-color-scheme`. It was an explicit decision: most team materials are read in light, and the system auto-switch made a deck that looked fine on the author's machine appear in muted tones for whoever opened it.

If the user asks for dark mode for a specific deck, add `data-theme="dark"` to `:root` in the deck's inline `<style>` (not in the skill). If they ask for a toggle, add it — the machinery is ready, only the button is missing.

### Talk mode (`--talk`)

By default the deck is read alone in the browser. With `--talk` it is inverted: the screen does not explain, **whoever is speaking explains**. The visible text collapses down to the headline, the real content moves to the speaker notes, and the unit stops being the slide and becomes the step.

Use the flag when the deck will be projected and narrated — a talk, a demo to the business, a defense, an in-person onboarding — and also when the user asks for it in other words ("so I can present it", "I'm going to give it in a meeting", "something Canva-like", "simple, straight to the point"). Do not use it for a deck sent by link with nobody accompanying it: without a narrator only a skeleton remains.

What it adds, besides large typography and columns without a box: sections whose giant title shrinks and pins to the corner (`data-layout="section"` + `data-section`), the negation mark for the "what it decided not to do" stretch (`.nope`, over a big icon), the guided walkthrough over an already drawn diagram (`.walk`), the component map that is touched live (`.cmap`) and the speaker notes (`<aside class="notes">`, `N` key).

**Before writing a deck with this flag, read `references/talk.md`**: it brings its own arc, the code of each piece and the rule most often broken — write first what will be said, and only then the headline that holds it.

### 3. Building

Start from `assets/deck-template.html`: copy it and replace the block of slides. It already brings the navigation (keyboard, buttons, swipe, index, progress bar, hash deep-link), the light/dark color system and the layout classes. **Do not rewrite that machinery**: it exists so that you spend the effort on the content and the demos, which is where it shows.

With `--talk`, also paste `assets/talk-overlay.html` whole at the end of the file and add `data-mode="talk"` to the `<div class="deck">`. The overlay replaces nothing: it overrides by cascade and runs after the base script.

Write the file in the session's scratchpad and publish it with the `Artifact` tool. The template already meets the Artifact rules — no `<!doctype>`, no `<html>`, no `<head>`, everything inline — and makes **a single external request**: the Google Fonts stylesheet that brings Inter and the Material Symbols icons. Those two hosts (`fonts.googleapis.com` and `fonts.gstatic.com`) are the only ones the Artifact CSP allows, and they are already handled with their degradation: if they do not load, the text falls back to system fonts and the icons hide. Anything else — another CDN, a remote image, a script — the CSP blocks silently and the deck looks broken. Your own images go embedded as `data:` URIs or published as Artifact files with the `files` parameter.

Pieces available in the template:

| Class | What for |
| --- | --- |
| `data-layout="title"` | Cover slide, centered and large |
| `.kicker` / `.lead` | Pre-title and subtitle |
| `.cols` | Two or three columns that collapse by themselves on mobile |
| `.card` | Bordered block, to contrast options or parts |
| `.callout` | The sentence that matters, highlighted |
| `.demo` + `.demo-controls` + `.ctrl` | Container of an interactive demo with its controls |
| `.badge` with `data-status` / `data-priority` | State or severity, with the semantic palette |
| `.frag` | Revealed on advance, one at a time |
| `.scroll-x` | Wrap wide tables and diagrams: the body never scrolls horizontally |
| `.mi` | Material Symbols icon; the icon name is the span's text |
| `.shot` | Real screenshot of the product, with its caption |
| `--talk` → `.nope` | Negation cross over an icon: "this is what it does not do" |
| `--talk` → `.walk` | Fully drawn diagram, with the focus moving step by step |
| `--talk` → `.cmap` | Component map touched live (mouse or keys 1-9) |
| `--talk` → `.notes` | What the speaker says and is not projected (`N` key) |

Each `<section class="slide">` needs `data-title="..."`, which feeds the index.

**Status colors.** If the active profile documents a status palette (AGENTS.md names it), use it; otherwise use the neutral default in `assets/deck-template.html`. The template brings a semantic palette, with its light and dark versions, in the tokens `--status-process` (something is in progress), `--status-success` (closed well), `--status-error` (failed, was cancelled, was rejected), `--status-warning` (partial or incomplete), `--status-neutral` (no activity) and `--priority-high` (urgent). The last is a **modifier**: it overlays the state, it does not replace it, so an item that is urgent and in progress carries both marks. Use them whenever a slide shows states, severities or results — so the deck speaks the same visual language as the product — and leave `--accent` for editorial emphasis. The short form is `<span class="badge" data-status="error">Failed</span>`; the word always travels with the color, because projected, red and orange get confused.

**Step reveal.** Put `.frag` on the elements that add a new idea, not on all of them. A diagram that builds in three parts teaches; a list where each bullet appears separately only makes people wait. If the slide has a single idea, it carries no `.frag`.

**Diagrams.** Draw them as inline SVG, with the same color tokens as the template (`var(--ink)`, `var(--accent)`, `var(--rule)`) so they survive dark mode. Never put text as an image. If the diagram shows nothing the title does not already say, remove it.

**Demos.** At least one per deck, and from the heart of the topic, not the margin. The patterns that work, with ready-to-copy code, are in `references/demos.md`; read it when you are about to write the demo. A good demo answers a question that stirs curiosity ("what if the hash changes by a single bit?"), is manipulated in a second and shows the effect in the same place on the screen.

### 4. Publishing

Publish with `Artifact`: a short and specific `title` (the topic, not "Interactive presentation"), a one-line `description`, a `favicon` of one or two emoji fitting the topic. If you iterate on the same deck afterwards, edit the file and publish again **with the same path** so it keeps the link.

Before publishing, go through this list:

- Each slide holds a single idea and its title announces it.
- The deck explains a mechanism, it does not enumerate components.
- There is at least one demo that can be touched and is central to the topic.
- The `.frag` build something; none exists only to animate.
- The only external thing is the template's Google Fonts stylesheet; no image or script goes out to the network.
- Icons are `.mi` with names that exist in Material Symbols, never emoji.
- Wide tables and diagrams are inside `.scroll-x`.
- Colors come from the tokens: the deck reads the same in light and dark.
- No fact of the topic is invented; what you do not know is not there.
- There are no secrets, tokens, passwords, personal data or anything sensitive in the deck: it is published and shared by link.
- With `--talk`: no screen has a paragraph, and all those that hold an argument have their notes written.

## When the request departs from the template

If the user asks for their own aesthetic (brand, company colors, a very different tone), load the `artifact-design` skill before writing and adapt the `:root` tokens — but keep the navigation machinery and the two-theme system. The template is the starting point, not a cage.

## What not to do

- **Fill with transition slides** ("Agenda", "Thank you", "Questions"): in a deck that is read alone, in the browser, they add nothing.
- **Repeat in the text what the demo already shows.** If you wrote the paragraph that explains what happens when moving the slider, either the demo or the paragraph is redundant.
- **Bullets longer than two lines.** If it does not fit in two lines it is a paragraph, and if it is a paragraph it is probably another slide.
- **Invent figures, benchmarks or quotes** to make the slide look nice. A number without a source is worse than no number.
