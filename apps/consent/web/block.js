// The administrators' tab: the keys of the systems that call the block, and its
// audit log. The shell hands it a launch token over the app bridge
// (/app-sdk.js, docs/APPS.md), and every call carries it.
const $ = (id) => document.getElementById(id);
let token = '';

const say = (text, failed = false) => {
  $('status').textContent = text;
  $('status').classList.toggle('failed', failed);
};

const when = (iso) => {
  const d = new Date(iso);
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}.${p(d.getMonth() + 1)}.${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
};

async function api(path, init = {}, again = true) {
  const res = await fetch(path, { ...init, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' } });
  // The launch token is short-lived: ask the shell for a fresh one, once.
  if (res.status === 401 && again) {
    token = await window.NexusApp.refreshToken();
    return api(path, init, false);
  }
  if (res.status === 401) throw new Error('Дахин нэвтэрнэ үү.');
  if (res.status === 403) throw new Error('Зөвхөн энэ блокийг ажиллуулдаг байгууллагын админ нээнэ.');
  if (!res.ok) throw new Error('Алдаа гарлаа, дахин оролдоно уу.');
  return res.status === 204 ? null : res.json();
}

// row is a line of a list: a title, what is under it, and maybe a button.
function row(title, under, action) {
  const li = document.createElement('li');
  const text = document.createElement('div');
  const p = document.createElement('p');
  p.textContent = title;
  const small = document.createElement('time');
  small.textContent = under;
  text.append(p, small);
  li.append(text);
  if (action) li.append(action);
  return li;
}

const guard = (fn) => async (event) => {
  event?.preventDefault();
  try {
    await fn();
  } catch (e) {
    say(e.message, true);
  }
};

async function loadKeys() {
  const { keys } = await api('/admin/keys');
  $('keys').replaceChildren(
    ...keys.map((k) => {
      let revoke = null;
      if (!k.revoked_at) {
        revoke = document.createElement('button');
        revoke.className = 'quiet danger';
        revoke.textContent = 'Хүчингүй болгох';
        revoke.setAttribute('aria-label', `Хүчингүй болгох: ${k.name}`);
        // A second press confirms: the system stops at once.
        revoke.onclick = guard(async () => {
          if (!revoke.dataset.sure) {
            revoke.dataset.sure = '1';
            revoke.textContent = 'Итгэлтэй байна уу?';
            return;
          }
          await api(`/admin/keys/${encodeURIComponent(k.id)}`, { method: 'DELETE' });
          await load();
        });
      }
      const state = k.revoked_at ? `хүчингүй болсон ${when(k.revoked_at)}` : `гаргасан ${when(k.created_at)}`;
      return row(k.name, `${k.permissions.join(', ')} · ${state}`, revoke);
    }),
  );
  say(keys.length ? '' : 'Түлхүүр алга. Эхнийхээ гаргана уу.');
}

let oldest = 0;
async function loadAudit(before = 0) {
  const { entries } = await api(`/admin/audit${before ? `?before=${before}` : ''}`);
  const rows = entries.map((e) => row(`${e.action} · ${e.target}`, `${when(e.at)} · ${e.actor}`));
  if (before) $('audit').append(...rows);
  else $('audit').replaceChildren(...rows);
  if (entries.length) oldest = entries.at(-1).id;
  $('older').hidden = entries.length < 100;
}

const load = () => Promise.all([loadKeys(), loadAudit()]);

$('older').onclick = guard(() => loadAudit(oldest));
$('add').onsubmit = guard(async () => {
  const permissions = [...document.querySelectorAll('#permissions input:checked')].map((i) => i.value);
  if (!permissions.length) throw new Error('Дор хаяж нэг эрх сонгоно уу.');
  const made = await api('/admin/keys', { method: 'POST', body: JSON.stringify({ name: $('name').value, permissions }) });
  $('add').reset();
  $('new-key').textContent = `Түлхүүрийг одоо хуулж авна уу, дахин харагдахгүй: ${made.key}`;
  $('new-key').hidden = false;
  await load();
});

async function start() {
  let config;
  try {
    config = await (await fetch('/config.json')).json();
    await new Promise((ok, fail) => {
      const s = document.createElement('script');
      s.src = config.sdk;
      s.onload = ok;
      s.onerror = fail;
      document.head.append(s);
    });
    // The SDK takes its host from the address, which whoever frames this page
    // writes: only this block's own platform is believed.
    if (!window.NexusApp.inHost || window.NexusApp.hostOrigin !== config.host) throw new Error('outside');
    token = window.NexusApp.launchToken || (await window.NexusApp.refreshToken());
  } catch {
    say('Энэ блокийг Nexus дотроос нээнэ үү.', true);
    return;
  }
  window.NexusApp.ready().catch(() => {});
  for (const p of config.permissions) {
    const label = document.createElement('label');
    const box = document.createElement('input');
    box.type = 'checkbox';
    box.value = p;
    label.append(box, ` ${p}`);
    $('permissions').append(label);
  }
  await guard(async () => {
    await load();
    $('signed-in').hidden = false;
  })();
}
start();
