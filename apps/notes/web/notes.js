// The tab: the shell hands it a launch token over the app bridge
// (/app-sdk.js, docs/APPS.md), and every API call carries it. The app keeps
// no session of its own.
const status = document.getElementById('status');
const form = document.getElementById('add');
const list = document.getElementById('notes');
let token = '';

const say = (text, failed = false) => {
  status.textContent = text;
  status.classList.toggle('failed', failed);
};

const when = (iso) => {
  const d = new Date(iso);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}.${p(d.getMonth() + 1)}.${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
};

async function api(path, init = {}, again = true) {
  const res = await fetch(path, { ...init, headers: { ...init.headers, Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' } });
  // The launch token is short-lived: ask the shell for a fresh one, once.
  if (res.status === 401 && again && window.NexusApp?.inHost) {
    token = await window.NexusApp.refreshToken();
    return api(path, init, false);
  }
  if (res.status === 401) throw new Error('Дахин нэвтэрнэ үү.');
  if (!res.ok && res.status !== 204) throw new Error('Алдаа гарлаа, дахин оролдоно уу.');
  return res.status === 204 ? null : res.json();
}

function render(notes) {
  list.replaceChildren(
    ...notes.map((n) => {
      const li = document.createElement('li');
      const text = document.createElement('div');
      const body = document.createElement('p');
      body.textContent = n.body;
      const at = document.createElement('time');
      at.dateTime = n.created_at;
      at.textContent = when(n.created_at);
      text.append(body, at);
      const remove = document.createElement('button');
      remove.className = 'quiet';
      remove.textContent = 'Устгах';
      remove.setAttribute('aria-label', `Устгах: ${n.body.slice(0, 40)}`);
      remove.onclick = async () => {
        try {
          await api(`/api/notes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
          await load();
        } catch (e) {
          say(e.message, true);
        }
      };
      li.append(text, remove);
      return li;
    }),
  );
}

async function load() {
  const { notes } = await api('/api/notes');
  render(notes);
  say(notes.length ? `${notes.length} тэмдэглэл` : 'Тэмдэглэл алга. Эхнийхээ бичээрэй.');
}

form.onsubmit = async (e) => {
  e.preventDefault();
  const body = document.getElementById('body');
  try {
    await api('/api/notes', { method: 'POST', body: JSON.stringify({ body: body.value }) });
    body.value = '';
    await load();
  } catch (err) {
    say(err.message, true);
  }
};

async function start() {
  try {
    const { sdk, host } = await (await fetch('/config.json')).json();
    await new Promise((ok, fail) => {
      const s = document.createElement('script');
      s.src = sdk;
      s.onload = ok;
      s.onerror = fail;
      document.head.append(s);
    });
    const app = window.NexusApp;
    // The SDK takes its host from the address, which whoever frames this page
    // writes: only this app's own platform is believed.
    if (!app.inHost || app.hostOrigin !== host) throw new Error('outside');
    token = app.launchToken || (await app.refreshToken());
    form.hidden = false;
    await load();
    app.ready().catch(() => {});
  } catch {
    say('Энэ app-ыг Nexus дотроос нээнэ үү.', true);
  }
}
start();
