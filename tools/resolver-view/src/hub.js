// State of the conversation between the browser and the session: messages, focus and the queue the
// agent waits on. The server is the only owner; browser and CLI are projections.
const fs = require('fs');
const path = require('path');

class Hub {
  constructor({ dir }) {
    this.dir = dir;
    fs.mkdirSync(dir, { recursive: true });
    this.messagesFile = path.join(dir, 'messages.jsonl');
    this.stateFile = path.join(dir, 'state.json');
    this.messages = readJsonl(this.messagesFile);
    const saved = readJson(this.stateFile) || {};
    this.delivered = saved.delivered || 0;
    this.focus = saved.focus || null;
    this.seq = this.messages.reduce((max, m) => Math.max(max, m.id), 0);
    this.listeners = new Set();
    this.waiters = [];
  }

  subscribe(fn) {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  emit(type, data) {
    for (const fn of this.listeners) fn(type, data);
  }

  add({ from, text, choices, replyTo }) {
    if (!['user', 'agent'].includes(from)) throw new Error('from must be "user" or "agent".');
    if (typeof text !== 'string' || !text.trim()) throw new Error('The message is empty.');
    const message = { id: ++this.seq, ts: new Date().toISOString(), from, text };
    if (Array.isArray(choices) && choices.length) message.choices = choices.map(String);
    if (replyTo) message.replyTo = Number(replyTo);
    this.messages.push(message);
    fs.appendFileSync(this.messagesFile, `${JSON.stringify(message)}\n`);
    this.emit('message', message);
    if (from === 'user') this.wakeWaiters();
    return message;
  }

  setFocus(focus) {
    this.focus = focus && focus.paso ? { paso: String(focus.paso), parte: focus.parte || null } : null;
    this.save();
    this.emit('focus', this.focus);
    return this.focus;
  }

  pendingForAgent() {
    return this.messages.filter((m) => m.from === 'user' && m.id > this.delivered);
  }

  takeForAgent() {
    const pending = this.pendingForAgent();
    if (pending.length) {
      this.delivered = pending[pending.length - 1].id;
      this.save();
      this.emit('delivered', this.delivered);
    }
    return pending;
  }

  // Resolves with the pending messages as soon as there is one, or with [] when the timeout expires.
  waitForAgent(timeoutMs) {
    if (this.pendingForAgent().length) return Promise.resolve(this.takeForAgent());
    return new Promise((resolve) => {
      const waiter = { resolve };
      waiter.timer = setTimeout(() => {
        this.waiters = this.waiters.filter((w) => w !== waiter);
        resolve([]);
      }, timeoutMs);
      this.waiters.push(waiter);
    });
  }

  wakeWaiters() {
    if (!this.waiters.length) return;
    const messages = this.takeForAgent();
    for (const w of this.waiters.splice(0)) {
      clearTimeout(w.timer);
      w.resolve(messages);
    }
  }

  snapshot() {
    return { messages: this.messages, focus: this.focus, delivered: this.delivered };
  }

  save() {
    fs.writeFileSync(this.stateFile, JSON.stringify({ delivered: this.delivered, focus: this.focus }, null, 2));
  }
}

function readJson(file) {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch {
    return null;
  }
}

// A malformed line must not hide the others.
function readJsonl(file) {
  if (!fs.existsSync(file)) return [];
  return fs
    .readFileSync(file, 'utf8')
    .split('\n')
    .filter(Boolean)
    .flatMap((line) => {
      try {
        const m = JSON.parse(line);
        return Number.isInteger(m.id) ? [m] : [];
      } catch {
        return [];
      }
    });
}

module.exports = { Hub };
