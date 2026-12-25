// The sign-in page: it starts a way to sign in, asks every second how it goes,
// and then what the person lets the service have.
const main = document.querySelector('#sign-in');
const el = (id) => document.getElementById(id);
const say = (what) => (el('status').textContent = what ? main.dataset[what] : '');
let timer;

// turn goes to another state of the page. Its heading gets the focus, so that a
// screen reader says what has changed and the keyboard goes on from there.
function turn(state, heading, step) {
  const same = main.dataset.state === state;
  main.dataset.state = state;
  el('language').hidden = state !== 'start' && state !== 'trouble';
  [...main.querySelectorAll('.steps li')].forEach((li, n) =>
    n + 1 === step ? li.setAttribute('aria-current', 'step') : li.removeAttribute('aria-current'),
  );
  const text = main.dataset[`h${heading[0].toUpperCase()}${heading.slice(1)}`];
  if (same && el('heading').textContent === text) return;
  el('heading').textContent = text;
  el('heading').focus();
}

async function call(path, body) {
  const response = await fetch(`/authorize/${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-XSRF-TOKEN': '1' },
    body: JSON.stringify({ transactionId: main.dataset.transaction, ...body }),
  });
  if (!response.ok) throw response.status;
  return response.json();
}

function ways(state = 'start') {
  clearTimeout(timer);
  el('ways').hidden = false;
  for (const id of ['proof', 'again', 'consent']) el(id).hidden = true;
  turn(state, 'start', 1);
}

function wrong(error) {
  ways('trouble');
  if (error === 404) {
    el('ways').hidden = true;
    turn('end', 'over', 1);
    say('over');
  } else {
    say(error === 429 ? 'many' : 'broken');
  }
}

let way; // scan, wallet or push; nobody knows after the page was loaded again
function show(s) {
  clearTimeout(timer);
  if (s.status === 'done') {
    el('ways').hidden = el('proof').hidden = el('consent').hidden = el('again').hidden = true;
    turn('end', 'done', 3);
    say('done');
    location.replace(s.goto);
    return;
  }
  if (s.status === 'none') return;
  const waiting = s.status === 'waiting';
  const consent = s.status === 'consent';
  el('ways').hidden = true;
  el('proof').hidden = !waiting;
  el('consent').hidden = !consent;
  el('again').hidden = consent;
  el('again').textContent = main.dataset[waiting ? 'otherWay' : 'again'];
  way ??= s.qr ? 'scan' : 'push';
  el('qr').hidden = !s.qr || way === 'push';
  el('how').hidden = way !== 'scan';
  el('how-push').hidden = way !== 'push';
  if (s.qr) el('qr').src = s.qr;
  el('code-line').hidden = !s.code;
  // With spaces a screen reader says the digits one by one.
  el('code').textContent = [...(s.code ?? '')].join(' ');
  turn(waiting ? 'waiting' : consent ? 'consent' : 'end', waiting ? way : s.status, consent ? 2 : 1);
  // A screen reader hears the status when it changes, not every second.
  const text = consent ? '' : main.dataset[s.status];
  if (el('status').textContent !== text) el('status').textContent = text;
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
  way = body.wallet ? 'wallet' : body.individualId ? 'push' : 'scan';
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
  // On the phone that has the application there is nothing to scan with, so
  // there the number comes first.
  if (matchMedia('(hover: none) and (pointer: coarse)').matches) {
    el('ways').append(el('push'), el('ways').querySelector('.or'), el('by-scan'), ...(el('wallet') ? [el('wallet')] : []));
    el('push').querySelector('button').classList.remove('quiet');
    el('scan').classList.add('quiet');
    el('scan-text').textContent = main.dataset.scanOther;
  }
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
