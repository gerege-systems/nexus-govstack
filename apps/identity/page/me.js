// The person's own page: adding a passkey, which only a script can ask for.
const button = document.getElementById('add-passkey');

async function call(body) {
  const response = await fetch('/me/passkey', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!response.ok) throw response.status;
  return response.status === 204 ? null : response.json();
}

if (button && window.PublicKeyCredential?.parseCreationOptionsFromJSON) {
  button.hidden = false;
  button.addEventListener('click', async () => {
    button.disabled = true;
    try {
      const { publicKey } = await call({});
      const credential = await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(publicKey) });
      await call({ credential: credential.toJSON() });
      location.reload();
    } catch {
      document.getElementById('passkey-status').textContent = button.dataset.failed;
      button.disabled = false;
    }
  });
}
