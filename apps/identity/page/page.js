// The sign-in page: it starts a way to sign in, asks every second how it goes,
// and then what the person lets the service have.
const main = document.querySelector('#sign-in');
const el = (id) => document.getElementById(id);
const say = (what) => (el('status').textContent = what ? main.dataset[what] : '');
let timer;

async function call(path, body) {
  const response = await fetch(`/authorize/${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-XSRF-TOKEN': '1' },
    body: JSON.stringify({ transactionId: main.dataset.transaction, ...body }),
  });
  if (!response.ok) throw response.status;
  return response.json();
}

function ways() {
  clearTimeout(timer);
  el('ways').hidden = false;
  for (const id of ['proof', 'again', 'consent']) el(id).hidden = true;
}

function wrong(error) {
  ways();
  if (error === 404) {
    el('ways').hidden = true;
    say('over');
  } else {
    say(error === 429 ? 'many' : 'broken');
  }
}

function show(s) {
  clearTimeout(timer);
  if (s.status === 'done') {
    el('ways').hidden = el('proof').hidden = el('consent').hidden = true;
    say('done');
    location.replace(s.goto);
    return;
  }
  if (s.status === 'none') return;
  const waiting = s.status === 'waiting';
  el('ways').hidden = true;
  el('proof').hidden = !waiting;
  el('consent').hidden = s.status !== 'consent';
  el('again').hidden = s.status === 'consent';
  el('qr').hidden = el('how').hidden = !s.qr;
  if (s.qr) el('qr').src = s.qr;
  el('code-line').hidden = !s.code;
  el('code').textContent = s.code ?? '';
  // A screen reader hears the status when it changes, not every second.
  const text = s.status === 'consent' ? '' : main.dataset[s.status];
  if (el('status').textContent !== text) el('status').textContent = text;
  if (s.status === 'consent') el('consent').querySelector('button').focus();
  if (waiting) timer = setTimeout(look, 1000);
}

let missed = 0;
async function look() {
  try {
    const s = await call('status');
    missed = 0;
    show(s);
  } catch (error) {
    // The network may be away for a moment.
    if (typeof error === 'number' || ++missed > 5) wrong(error);
    else timer = setTimeout(look, 2000);
  }
}

async function start(body) {
  el('ways').hidden = true;
  say('waiting');
  try {
    show(await call('start', body));
  } catch (error) {
    wrong(error);
  }
}

async function answer(body) {
  for (const b of el('consent').querySelectorAll('button')) b.disabled = true;
  try {
    show(await call('consent', body));
  } catch (error) {
    for (const b of el('consent').querySelectorAll('button')) b.disabled = false;
    wrong(error);
  }
}

if (main) {
  el('scan').addEventListener('click', () => start({}));
  el('wallet')?.addEventListener('click', () => start({ wallet: true }));
  el('push').addEventListener('submit', (event) => {
    event.preventDefault();
    start({ individualId: el('number').value.trim() });
  });
  el('again').addEventListener('click', () => {
    say('');
    ways();
  });
  el('consent').addEventListener('submit', (event) => {
    event.preventDefault();
    const claims = [...el('consent').querySelectorAll('[name=claim]:checked')].map((box) => box.value);
    answer({ accept: true, claims });
  });
  el('refuse').addEventListener('click', () => answer({ accept: false, claims: [] }));
  look(); // the page may have been loaded again
}
