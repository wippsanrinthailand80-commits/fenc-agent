// FenC Web UI — no framework, no build step. Uses textContent for all data.
const $ = (id) => document.getElementById(id);
const state = {
  status: null,
  sessions: [],
  session: null,
  busy: false,
};

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = text;
  return n;
}

function foot(text) { $('footStatus').textContent = text; }

async function api(path, options) {
  const res = await fetch(path, options);
  if (!res.ok) throw new Error(`${res.status} ${await res.text()}`);
  return res.json();
}

async function loadStatus() {
  try {
    const status = await api('/api/status');
    state.status = status;
    $('version').textContent = status.version;
    $('context').textContent = `root: ${status.root}`;
    $('footRight').textContent = `FenC v${status.version} · ${status.tools} tools · ${status.skills.length} skills`;
    $('toolCount').textContent = status.tools;

    const pill = $('statusPill');
    pill.textContent = `${status.provider} / ${status.model || 'no model'}`;
    pill.className = 'pill ' + (status.model ? 'live' : 'off');

    renderList('tools', status.tool_names || [], null);
    renderList('skills', status.skills, null);

    const current = status.provider.startsWith('local') ? 'local' : status.provider.split(' ')[0];
    await loadModels(current, status.model);

    const sessions = await api('/api/sessions');
    state.sessions = sessions;
    renderSessions();
  } catch (e) {
    foot('error: ' + e.message);
    $('statusPill').textContent = 'offline';
    $('statusPill').className = 'pill off';
  }
}

function renderList(id, items, onPick) {
  const root = $(id);
  root.replaceChildren();
  for (const item of items) {
    const row = el('div', 'item');
    row.appendChild(el('span', 'dot', '·'));
    row.appendChild(el('span', '', item));
    if (onPick) { row.onclick = () => onPick(item); }
    root.appendChild(row);
  }
  if (!items.length) root.appendChild(el('div', 'item', '—'));
}

function renderSessions() {
  const root = $('sessions');
  root.replaceChildren();
  if (!state.sessions.length) {
    root.appendChild(el('div', 'item', 'no sessions yet'));
    return;
  }
  for (const s of state.sessions) {
    const row = el('div', 'item' + (state.session === s.id ? ' active' : ''));
    row.title = s.title;
    row.appendChild(el('span', 'dot', '❯'));
    row.appendChild(el('span', '', s.title || 'untitled'));
    row.onclick = () => openSession(s.id);
    root.appendChild(row);
  }
}

async function loadModels(provider, selected) {
  const select = $('model');
  const providers = ['openai', 'anthropic', 'gemini', 'openrouter', 'groq', 'deepseek', 'mistral', 'together', 'ollama', 'lmstudio', 'local'];
  const psel = $('provider');
  psel.replaceChildren();
  for (const p of providers) {
    const opt = el('option', '', p);
    opt.value = p;
    psel.appendChild(opt);
  }
  psel.value = providers.includes(provider) ? provider : 'openai';
  psel.onchange = async () => {
    try {
      const data = await api('/api/models?provider=' + encodeURIComponent(psel.value));
      state.status.model = data.models[0] || '';
      fillModels(data.models, state.status.model);
      foot('models loaded for ' + psel.value);
    } catch (e) { foot('models error: ' + e.message); }
  };

  try {
    const data = await api('/api/models?provider=' + encodeURIComponent(provider));
    fillModels(data.models, selected);
  } catch (e) {
    fillModels([], null);
  }
}

function fillModels(models, selected) {
  const select = $('model');
  select.replaceChildren();
  if (!models.length) {
    select.appendChild(el('option', '', '(none)'));
    return;
  }
  for (const m of models) {
    const opt = el('option', '', m);
    opt.value = m;
    if (m === selected) opt.selected = true;
    select.appendChild(opt);
  }
}

async function applyModel() {
  try {
    const body = JSON.stringify({ provider: $('provider').value, model: $('model').value });
    await api('/api/model', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body });
    await loadStatus();
    foot('model applied');
  } catch (e) { foot('model error: ' + e.message); }
}
$('provider').addEventListener('change', applyModel);
$('model').addEventListener('change', applyModel);

async function openSession(id) {
  try {
    const sess = await api('/api/session?id=' + encodeURIComponent(id));
    state.session = id;
    renderSessions();
    $('messages').replaceChildren();
    for (const m of sess.messages) {
      if (!m.content) continue;
      addMessage(m.role === 'user' ? 'user' : 'agent', m.content);
    }
    foot(`session ${id}`);
  } catch (e) { foot('session error: ' + e.message); }
}

function clearEmpty() {
  const empty = $('empty');
  if (empty) empty.remove();
}

function addMessage(kind, text) {
  clearEmpty();
  const msg = el('div', 'msg ' + kind);
  msg.appendChild(el('div', 'who', kind === 'user' ? 'you' : 'fenc'));
  const body = el('div', 'body');
  body.textContent = text;
  msg.appendChild(body);
  $('messages').appendChild(msg);
  scrollBottom();
  return body;
}

function addStep(detail, blocked) {
  clearEmpty();
  const row = el('div', 'step' + (blocked ? ' blocked' : ''));
  const tag = el('span', 'tag', blocked ? 'blocked ' : 'step ');
  row.appendChild(tag);
  row.appendChild(document.createTextNode(detail || ''));
  $('messages').appendChild(row);
  scrollBottom();
}

function scrollBottom() {
  const m = $('messages');
  m.scrollTop = m.scrollHeight;
}

async function send(prompt) {
  if (state.busy || !prompt.trim()) return;
  state.busy = true;
  $('send').disabled = true;
  addMessage('user', prompt);
  $('prompt').value = '';

  const body = addMessage('agent', '');
  const cursor = el('span', 'cursor', '');
  body.appendChild(cursor);
  let text = '';

  try {
    const res = await fetch('/api/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        prompt,
        session_id: state.session,
        allow_risky: $('risky').checked,
      }),
    });
    if (!res.ok) throw new Error(`${res.status} ${await res.text()}`);

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      let idx;
      while ((idx = buffer.indexOf('\n\n')) >= 0) {
        const chunk = buffer.slice(0, idx);
        buffer = buffer.slice(idx + 2);
        for (const line of chunk.split('\n')) {
          if (!line.startsWith('data:')) continue;
          let ev;
          try { ev = JSON.parse(line.slice(5).trim()); } catch (_) { continue; }
          if (ev.type === 'token') {
            text += ev.text || '';
            body.textContent = text;
            body.appendChild(cursor);
            scrollBottom();
          } else if (ev.type === 'step') {
            cursor.remove();
            addStep(ev.detail || ev.tool, !!ev.blocked);
            body.appendChild(cursor);
          } else if (ev.type === 'error') {
            cursor.remove();
            body.textContent = text || 'error';
            addStep('error: ' + ev.message, true);
          } else if (ev.type === 'done') {
            cursor.remove();
            text = ev.answer || text;
            body.textContent = text;
            if (ev.session_id && ev.session_id !== state.session) {
              state.session = ev.session_id;
              state.sessions = await api('/api/sessions');
              renderSessions();
            }
          }
        }
      }
    }
    if (cursor.isConnected) cursor.remove();
    foot('done');
  } catch (e) {
    cursor.remove();
    body.textContent = text || 'request failed';
    addStep('error: ' + e.message, true);
    foot('error');
  } finally {
    state.busy = false;
    $('send').disabled = false;
    $('prompt').focus();
  }
}

$('composer').addEventListener('submit', (e) => {
  e.preventDefault();
  send($('prompt').value);
});
$('prompt').addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && !e.shiftKey) {
    e.preventDefault();
    send($('prompt').value);
  }
});
$('newSession').addEventListener('click', () => {
  state.session = null;
  $('messages').replaceChildren();
  renderSessions();
  $('prompt').focus();
  foot('new session');
});

loadStatus();
