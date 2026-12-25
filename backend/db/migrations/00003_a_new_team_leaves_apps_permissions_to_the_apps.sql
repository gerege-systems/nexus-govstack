-- A new team's manager and user start with the platform's own permissions only.
--
-- seed_workspace_access_roles gave them every registered code by its suffix,
-- apps' codes too, without asking whether the app meant it for administrators
-- alone or for other roles. Installing an app grants its codes by the app's own
-- answer, so the seed leaves them to that. The administrator role still starts
-- with every code, and a personal home, whose one member owns it, is unchanged.
-- Teams that exist keep the grants they have. Works with the previous release,
-- which grants an app's codes at installation the same way.

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.seed_workspace_access_roles() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.type = 'personal' THEN
        -- The membership trigger looks for exactly this row. Rename it and the
        -- owner of a home is left without permissions: the two triggers are tied
        -- together by it.
        INSERT INTO roles (workspace_id, code, name, description, is_system)
        VALUES (NEW.id, 'user', 'User', 'Standard read access and self-service actions', TRUE)
        ON CONFLICT (workspace_id, code) DO NOTHING;

        INSERT INTO role_permissions (role_id, permission_id)
        SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
        WHERE r.workspace_id = NEW.id AND r.code = 'user' AND p.code LIKE '%.read' AND NOT p.root_only
        ON CONFLICT DO NOTHING;

        RETURN NEW;
    END IF;

    INSERT INTO roles (workspace_id, code, name, description, is_system)
    VALUES
        (NEW.id, 'admin', 'Administrator', 'Full access to this workspace', TRUE),
        (NEW.id, 'manager', 'Manager', 'Operational access to installed apps', TRUE),
        (NEW.id, 'user', 'User', 'Standard read access and self-service actions', TRUE)
    ON CONFLICT (workspace_id, code) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
    WHERE r.workspace_id = NEW.id AND NOT p.root_only AND (
        r.code = 'admin'
        OR (r.code = 'manager' AND p.code IN ('ai.read', 'workspace.read', 'workspace.manage'))
        OR (r.code = 'user' AND p.code IN ('ai.read', 'workspace.read'))
    ) ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.seed_workspace_access_roles() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.type = 'personal' THEN
        -- The membership trigger looks for exactly this row. Rename it and the
        -- owner of a home is left without permissions: the two triggers are tied
        -- together by it.
        INSERT INTO roles (workspace_id, code, name, description, is_system)
        VALUES (NEW.id, 'user', 'User', 'Standard read access and self-service actions', TRUE)
        ON CONFLICT (workspace_id, code) DO NOTHING;

        INSERT INTO role_permissions (role_id, permission_id)
        SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
        WHERE r.workspace_id = NEW.id AND r.code = 'user' AND p.code LIKE '%.read' AND NOT p.root_only
        ON CONFLICT DO NOTHING;

        RETURN NEW;
    END IF;

    INSERT INTO roles (workspace_id, code, name, description, is_system)
    VALUES
        (NEW.id, 'admin', 'Administrator', 'Full access to this workspace', TRUE),
        (NEW.id, 'manager', 'Manager', 'Operational access to installed apps', TRUE),
        (NEW.id, 'user', 'User', 'Standard read access and self-service actions', TRUE)
    ON CONFLICT (workspace_id, code) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
    WHERE r.workspace_id = NEW.id AND NOT p.root_only AND (
        r.code = 'admin'
        OR (r.code = 'manager' AND (p.code LIKE '%.read' OR p.code LIKE '%.manage'))
        OR (r.code = 'user' AND p.code LIKE '%.read')
    ) ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
