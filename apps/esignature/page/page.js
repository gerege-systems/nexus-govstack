// The page on which a person says who they are, by a pseudonym, and then waits
// for the signature that they make on their phone.
const main = document.querySelector('#sign');
const el = (id) => document.getElementById(id);
const said = (what) => main.dataset[`say${what[0].toUpperCase()}${what.slice(1)}`];

async function call(path, body) {
  const response = await fetch(`/v1/sign/interactivePseudonym/${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  if (!response.ok) throw response.status;
  return response.json();
}

function ask(what) {
  el('who').hidden = false;
  el('again').hidden = el('code-line').hidden = true;
  el('status').textContent = what ? said(what) : '';
}

let missed = 0;
async function look(signatureId) {
  try {
    const s = await call('status', { signatureId });
    missed = 0;
    show(s);
  } catch (error) {
    // The network may be away for a moment.
    if (typeof error === 'number' || ++missed > 5) ask('broken');
    else setTimeout(look, 2000, signatureId);
  }
}

function show(s) {
  const going = s.status === 'waiting' || s.status === 'finishing';
  el('who').hidden = true;
  el('again').hidden = going || s.status === 'done';
  el('code-line').hidden = !s.code;
  el('code').textContent = s.code ?? '';
  // A screen reader hears the status when it changes, not every second.
  if (el('status').textContent !== said(s.status)) el('status').textContent = said(s.status);
  if (s.status === 'done') location.replace(s.goto);
  if (going) setTimeout(look, 1000, s.signatureId);
}

if (main) {
  el('who').addEventListener('submit', async (event) => {
    event.preventDefault();
    const { format, hash, hashType, dataToBeDisplayed, nonce, state, callbackUrl } = main.dataset;
    const button = el('who').querySelector('button');
    button.disabled = true;
    try {
      show(await call('start', { format, hash, hashType, dataToBeDisplayed, nonce, state, callbackUrl, pseudonym: el('pseudonym').value }));
    } catch (error) {
      ask(error === 429 ? 'many' : 'broken');
    }
    button.disabled = false;
  });
  el('again').addEventListener('click', () => {
    ask();
    el('pseudonym').focus();
  });
}
