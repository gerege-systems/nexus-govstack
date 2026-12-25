-- A founder's deletion of a team keeps an administrator's suspension of it.
--
-- schedule_workspace_deletion wrote its own reason over the administrator's,
-- and cancel_workspace_deletion reopens whatever carries that reason: scheduling
-- a deletion and taking it back lifted the suspension. The reason is now written
-- only on a team that was open. Works with the previous release: the function's
-- name, arguments, answers and rights are the same.

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) RETURNS timestamp with time zone
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    due TIMESTAMPTZ;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: a session acts only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- The founder, and still an active admin or root.
    IF NOT EXISTS (
        SELECT 1 FROM registry.workspaces t
          JOIN workspace.members m ON m.workspace_id = t.id AND m.user_id = p_user_id AND m.active
          JOIN workspace.member_roles mr ON mr.member_id = m.id
          JOIN workspace.roles r ON r.id = mr.role_id AND r.code IN ('admin', 'root')
         WHERE t.id = p_workspace_id AND t.founded_by = p_user_id AND t.type = 'team') THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: only its founder, still its admin, may delete it'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    UPDATE registry.workspaces
       SET deletion_scheduled_at = NOW() + INTERVAL '30 days',
           suspended_at = COALESCE(suspended_at, NOW()),
           -- An administrator's suspension stays theirs: cancelling a deletion
           -- lifts only what the founder closed.
           suspension_reason = CASE WHEN suspended_at IS NULL THEN 'deleted by its founder' ELSE suspension_reason END
     WHERE id = p_workspace_id AND deletion_scheduled_at IS NULL
    RETURNING deletion_scheduled_at INTO due;
    IF due IS NULL THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: already scheduled'
            USING ERRCODE = 'object_not_in_prerequisite_state';
    END IF;

    UPDATE workspace.sessions SET revoked_at = NOW()
     WHERE workspace_id = p_workspace_id AND revoked_at IS NULL AND expires_at > NOW();
    INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
    VALUES (p_workspace_id, p_user_id::text, 'workspace.deletion.founder_scheduled', 'workspace',
            jsonb_build_object('due', due));
    RETURN due;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) RETURNS timestamp with time zone
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    due TIMESTAMPTZ;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: a session acts only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- The founder, and still an active admin or root.
    IF NOT EXISTS (
        SELECT 1 FROM registry.workspaces t
          JOIN workspace.members m ON m.workspace_id = t.id AND m.user_id = p_user_id AND m.active
          JOIN workspace.member_roles mr ON mr.member_id = m.id
          JOIN workspace.roles r ON r.id = mr.role_id AND r.code IN ('admin', 'root')
         WHERE t.id = p_workspace_id AND t.founded_by = p_user_id AND t.type = 'team') THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: only its founder, still its admin, may delete it'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    UPDATE registry.workspaces
       SET deletion_scheduled_at = NOW() + INTERVAL '30 days',
           suspended_at = COALESCE(suspended_at, NOW()),
           suspension_reason = 'deleted by its founder'
     WHERE id = p_workspace_id AND deletion_scheduled_at IS NULL
    RETURNING deletion_scheduled_at INTO due;
    IF due IS NULL THEN
        RAISE EXCEPTION 'schedule_workspace_deletion: already scheduled'
            USING ERRCODE = 'object_not_in_prerequisite_state';
    END IF;

    UPDATE workspace.sessions SET revoked_at = NOW()
     WHERE workspace_id = p_workspace_id AND revoked_at IS NULL AND expires_at > NOW();
    INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
    VALUES (p_workspace_id, p_user_id::text, 'workspace.deletion.founder_scheduled', 'workspace',
            jsonb_build_object('due', due));
    RETURN due;
END
$$;
-- +goose StatementEnd
