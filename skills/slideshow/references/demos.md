# Interactive demo patterns

A demo earns its place when **manipulating the thing teaches something the paragraph cannot**: a non-linear relation, a threshold, a chain effect, an intuition that corrects itself. If the user moves the control and the only thing that changes is a number that was already written above, it is not a demo: it is expensive decoration.

Pick the pattern by what the topic needs to show.

| What you want understood | Pattern |
| --- | --- |
| A parameter has a non-obvious effect | 1. Slider → result |
| Two approaches compare better side by side | 2. A/B toggle |
| Something goes through stages and changes in each | 3. Step-by-step walkthrough |
| A rule applies to any input | 4. Free input → transformation |
| The system has states and transitions | 5. Clickable state machine |

All of them use the classes that `assets/deck-template.html` already brings (`.demo`, `.demo-controls`, `.ctrl`, `.readout`) and the color tokens, so they inherit the light/dark theme with no extra CSS.

Common rule: **each demo is self-contained**. Put the script inside the same slide, with its own prefixed IDs (`d3-slider`, not `slider`), so slides can be added or removed without breaking anything.

---

## 1. Slider → result

The workhorse. One control, one visible effect, in the same glance.

```html
<div class="demo">
  <div class="demo-controls">
    <div class="ctrl">
      <label for="d2-n">Retries</label>
      <input type="range" id="d2-n" min="0" max="8" value="3">
      <output id="d2-n-out">3</output>
    </div>
  </div>
  <svg id="d2-viz" viewBox="0 0 600 160" role="img" aria-label="Failure probability"></svg>
  <p class="readout" id="d2-read"></p>
</div>
<script>
(function () {
  const n = document.getElementById('d2-n');
  const out = document.getElementById('d2-n-out');
  const read = document.getElementById('d2-read');
  const viz = document.getElementById('d2-viz');
  function draw() {
    const k = +n.value;
    out.textContent = k;
    const p = Math.pow(0.2, k + 1);            // the topic's model
    viz.innerHTML = `<rect x="0" y="60" width="${580 * (1 - p)}" height="40"
      fill="var(--accent)" rx="6"></rect>`;
    read.textContent = `Probability of success: ${((1 - p) * 100).toFixed(2)}%`;
  }
  n.addEventListener('input', draw);
  draw();
})();
</script>
```

Details that matter: the `<output>` always shows the current value (a slider without a number is guesswork), and `draw()` is called once at the start so the demo does not begin empty.

## 2. A/B toggle

For "with this" against "without this". The trick is that **the rest of the screen must not move** when switching: if the layout jumps, the eye loses the comparison.

```html
<div class="demo">
  <div class="demo-controls">
    <button id="d4-a">No cache</button>
    <button id="d4-b" class="ghost">With cache</button>
  </div>
  <div id="d4-stage" style="min-height:180px"></div>
</div>
```

Keep the container height fixed (`min-height`) and mark the active button by toggling the `ghost` class.

## 3. Step-by-step walkthrough

A fixed diagram where a highlight advances: the request crossing the architecture, the data passing through the pipeline. It teaches the order and the responsibility of each stage better than six static arrows.

```html
<div class="demo">
  <div class="demo-controls">
    <button id="d5-prev" class="ghost">Previous</button>
    <button id="d5-next">Next step</button>
    <span class="readout" id="d5-label"></span>
  </div>
  <svg viewBox="0 0 640 120" id="d5-viz"><!-- nodes with id="stage-0", "stage-1", ... --></svg>
</div>
<script>
(function () {
  const steps = [
    { id: 'stage-0', txt: 'The client signs the request with its private key.' },
    { id: 'stage-1', txt: 'The gateway validates the signature and adds the trace id.' },
  ];
  let i = 0;
  const label = document.getElementById('d5-label');
  function render() {
    steps.forEach((p, n) => {
      const el = document.getElementById(p.id);
      if (el) el.setAttribute('fill', n === i ? 'var(--accent)' : 'var(--rule)');
    });
    label.textContent = `${i + 1}/${steps.length} — ${steps[i].txt}`;
  }
  document.getElementById('d5-next').onclick = () => { i = (i + 1) % steps.length; render(); };
  document.getElementById('d5-prev').onclick = () => { i = (i + steps.length - 1) % steps.length; render(); };
  render();
})();
</script>
```

Watch out for a trap: if this pattern is the whole slide, use the template's `.frag` instead of your own buttons and let the deck's arrows drive the advance. Your own buttons are justified when the user has to be able to go back and forth without leaving the slide.

## 4. Free input → transformation

For rules that apply to anything: tokenizers, hashes, parsers, validations, data normalization. The moment the person types *their* case and sees the rule act on it is where the definition stops being abstract.

```html
<input type="text" id="d6-in" value="hello world" style="width:100%;padding:10px;
  border:1px solid var(--rule);border-radius:8px;background:var(--bg);color:var(--ink);font:inherit">
<div class="readout" id="d6-out" style="margin-top:14px"></div>
```

Compute on the `input` event, with no button in between: immediacy is half the effect. And handle the empty case with a calm text, not an error.

Remember that the template ignores the arrows while focus is in a text field, so typing here does not change slides.

## 5. Clickable state machine

States as nodes and transitions as available actions: you click the transition and the state changes. It works for life cycles (a ticket, an order, a session) because it lets you test the question that always comes up: "and from here, can it go back?".

Show only the valid transitions from the current state; invalid ones not existing teaches more than an error sign.

---

## Animations and the `slide:enter` event

If the demo animates something, start it when the slide comes into view and stop it when it leaves — an animation running on an invisible slide wastes battery and breaks the rhythm.

```js
const slide = document.currentScript.closest('.slide');
slide.addEventListener('slide:enter', reset);
```

Respect `prefers-reduced-motion`: if it is active, show the final state instead of the animation.

```js
const still = matchMedia('(prefers-reduced-motion: reduce)').matches;
```

## Minimum accessibility

Each control with its `<label>`; each informative SVG with `role="img"` and an `aria-label` that says what it shows; nothing that depends only on color to be told apart (add shape, position or text). It is not bureaucracy: a deck is projected, and on a projector the contrast is always worse than on your monitor.
