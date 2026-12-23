-- Colleagues of the demo account in its first workspace, and the blocks offered
-- in the App Store. The people are made up and nobody can sign in as them: '!'
-- is no password's hash.
INSERT INTO registry.users (email, password_hash, name) VALUES
  ('saraa@example.mn', '!', 'Д. Сараа'),
  ('bat@example.mn', '!', 'Б. Бат'),
  ('oyunaa@example.mn', '!', 'Г. Оюунаа'),
  ('temuulen@example.mn', '!', 'Т. Тэмүүлэн')
ON CONFLICT (email) DO NOTHING;
INSERT INTO workspace.members (workspace_id, user_id)
SELECT '00000000-0000-0000-0000-000000000001', id FROM registry.users
WHERE email IN ('saraa@example.mn', 'bat@example.mn', 'oyunaa@example.mn', 'temuulen@example.mn')
ON CONFLICT (workspace_id, user_id) DO NOTHING;
INSERT INTO registry.local_apps (app_id)
SELECT id FROM registry.apps WHERE id IN ('mn.gerege.identity', 'mn.gerege.messaging', 'mn.gerege.consent', 'mn.gerege.esignature',
  'mn.gerege.registries', 'mn.gerege.workflow', 'mn.gerege.registration')
ON CONFLICT DO NOTHING;
