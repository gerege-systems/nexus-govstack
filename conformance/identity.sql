-- What GovStack's Identity tests take to be there: sign-in pages that somebody
-- has open, by ids that are written in the tests. A real id is a secret that the
-- block makes, so they can come to be only here. The client is made before, by
-- the API.
INSERT INTO transactions (hash, client_id, redirect_uri, scopes, voluntary, expires_at)
SELECT sha256(convert_to(id, 'UTF8')), 'conformance', 'http://example.org/callback', '{openid}', '{name,given_name}', now() + interval '1 hour'
FROM unnest(ARRAY['transactionId01', 'transactionId02', 'transactionId03', 'transactionId04',
    'transaction_id_003', 'transaction_id_004', 'transactionIdToBeExpired']) id;
