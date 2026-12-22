-- Baseline: the end result of nexus-light migrations 00001-00244 in one file (2026-12-19).
--
-- nexus-platform starts from a new database, so the old migrations need not be run again.
-- This one file creates the whole schema, the initial data (countries, permissions, the developer
-- workspace), the roles and the grants. There is no console: the operator and dwh_reader roles are not
-- created or granted anything (old 00244). The tables and SQL functions of unused features (e-signature,
-- reports, partners, service ratings, profile details, messenger) are left out as well.
--
-- How it was made: the old migrations were run on an empty database and dumped with `pg_dump --no-owner
-- --column-inserts` (without goose_db_version). Roles and database settings are not part of pg_dump, so
-- they are written by hand at the top. Its pg_dump is identical to that of the old files.

-- +goose Up
-- +goose StatementBegin
-- Roles are cluster-wide: created when missing, and given the attributes the
-- migrations they come from gave them when they already exist.
DO $roles$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gerege_nexus_workspace') THEN
        CREATE ROLE gerege_nexus_workspace NOLOGIN NOINHERIT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gerege_nexus_public') THEN
        CREATE ROLE gerege_nexus_public NOLOGIN NOINHERIT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gerege_nexus_api') THEN
        CREATE ROLE gerege_nexus_api LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT;
        RAISE NOTICE 'created role "gerege_nexus_api" with no password; set one with ALTER ROLE before pointing DATABASE_URL at it';
    ELSE
        ALTER ROLE gerege_nexus_api LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'monitoring') THEN
        CREATE ROLE monitoring LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT;
        RAISE NOTICE 'created role "monitoring" with no password; set one with ALTER ROLE before starting postgres_exporter';
    END IF;
    -- Every database this platform runs in gets the same settings on its roles.
    ALTER ROLE gerege_nexus_workspace SET search_path = workspace, registry;
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO monitoring, gerege_nexus_api', current_database());
    EXECUTE format('ALTER DATABASE %I SET search_path = workspace, registry, platform', current_database());
    -- No runtime role creates temporary objects (they shadow real tables
    -- through pg_temp in search_path). A database grant, so pg_dump does not
    -- carry it.
    EXECUTE format('REVOKE TEMPORARY ON DATABASE %I FROM PUBLIC', current_database());
END
$roles$;

GRANT pg_monitor TO monitoring;
GRANT gerege_nexus_workspace, gerege_nexus_public TO gerege_nexus_api;
--
-- PostgreSQL database dump
--


-- Dumped from database version 18.7 (Debian 18.7-1.pgdg13+5)
-- Dumped by pg_dump version 18.7 (Debian 18.7-1.pgdg13+5)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: platform; Type: SCHEMA; Schema: -; Owner: -
--

CREATE SCHEMA platform;


--
-- Name: registry; Type: SCHEMA; Schema: -; Owner: -
--

CREATE SCHEMA registry;


--
-- Name: workspace; Type: SCHEMA; Schema: -; Owner: -
--

CREATE SCHEMA workspace;


--
-- Name: pg_trgm; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;


--
-- Name: EXTENSION pg_trgm; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION pg_trgm IS 'text similarity measurement and index searching based on trigrams';


--
-- Name: assign_default_member_role(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.assign_default_member_role() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO member_roles (member_id, role_id)
    SELECT NEW.id, r.id FROM roles r
    WHERE r.workspace_id = NEW.workspace_id AND r.code = 'user' AND r.active
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;


--
-- Name: enforce_member_role_workspace(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.enforce_member_role_workspace() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM members m
        JOIN roles r ON r.id = NEW.role_id
        WHERE m.id = NEW.member_id AND m.workspace_id = r.workspace_id
    ) THEN
        RAISE EXCEPTION 'member and role must belong to the same workspace';
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: seed_workspace_access_roles(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.seed_workspace_access_roles() RETURNS trigger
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


--
-- Name: cancel_workspace_deletion(uuid, uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.cancel_workspace_deletion(p_user_id uuid, p_workspace_id uuid) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'cancel_workspace_deletion: a session acts only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- Only what the founder scheduled; an operator's is not undone here.
    UPDATE registry.workspaces
       SET deletion_scheduled_at = NULL, suspended_at = NULL, suspension_reason = ''
     WHERE id = p_workspace_id AND founded_by = p_user_id
       AND deletion_scheduled_at IS NOT NULL AND suspension_reason = 'deleted by its founder';
    IF NOT FOUND THEN
        RAISE EXCEPTION 'cancel_workspace_deletion: nothing of yours to restore'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
    VALUES (p_workspace_id, p_user_id::text, 'workspace.deletion.founder_cancelled', 'workspace', '{}'::jsonb);
END
$$;


--
-- Name: eid_flow_check(character varying, character varying); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_check(p_session character varying, p_token_hash character varying) RETURNS character varying
    LANGUAGE sql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
    SELECT CASE
        WHEN f.session_id IS NULL THEN 'unbound'
        WHEN f.consumed_at IS NOT NULL THEN 'spent'
        WHEN f.expires_at > clock_timestamp() THEN 'held'
        ELSE 'unbound'
    END::varchar(16)
      FROM (SELECT 1) AS one
      LEFT JOIN registry.eid_flows f
        ON f.session_id = p_session AND f.token_hash = p_token_hash
$$;


--
-- Name: eid_flow_consume(character varying, character varying); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_consume(p_session character varying, p_token_hash character varying) RETURNS character varying
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
BEGIN
    UPDATE registry.eid_flows SET consumed_at = clock_timestamp()
     WHERE session_id = p_session AND token_hash = p_token_hash
       AND consumed_at IS NULL AND expires_at > clock_timestamp();
    IF FOUND THEN
        RETURN 'ok';
    END IF;
    IF EXISTS (SELECT 1 FROM registry.eid_flows
                WHERE session_id = p_session AND token_hash = p_token_hash
                  AND consumed_at IS NOT NULL) THEN
        RETURN 'spent';
    END IF;
    RETURN 'unbound';
END
$$;


--
-- Name: eid_flow_open(character varying, character varying, timestamp with time zone); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_open(p_session character varying, p_token_hash character varying, p_expires timestamp with time zone) RETURNS boolean
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
BEGIN
    INSERT INTO registry.eid_flows (session_id, token_hash, expires_at)
    VALUES (p_session, p_token_hash, p_expires)
    ON CONFLICT (session_id) DO NOTHING;
    RETURN FOUND;
END
$$;


--
-- Name: eid_flow_record(character varying, character varying, uuid, uuid, character varying); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_record(p_session character varying, p_token_hash character varying, p_user uuid, p_workspace uuid, p_challenge character varying) RETURNS boolean
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
BEGIN
    UPDATE registry.eid_flows
       SET finished_user = p_user, finished_workspace = p_workspace, finished_challenge = p_challenge
     WHERE session_id = p_session AND token_hash = p_token_hash AND consumed_at IS NOT NULL;
    RETURN FOUND;
END
$$;


--
-- Name: eid_flow_refinish(character varying, character varying, interval); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_refinish(p_session character varying, p_token_hash character varying, p_within interval) RETURNS jsonb
    LANGUAGE sql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
    SELECT jsonb_build_object('user_id', f.finished_user, 'workspace_id', f.finished_workspace,
                              'challenge', COALESCE(f.finished_challenge, ''))
      FROM registry.eid_flows f
     WHERE f.session_id = p_session AND f.token_hash = p_token_hash
       AND f.consumed_at IS NOT NULL AND f.finished_user IS NOT NULL
       AND f.consumed_at > clock_timestamp() - p_within
       AND f.expires_at > clock_timestamp()
$$;


--
-- Name: eid_flow_reopen(character varying, character varying); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_flow_reopen(p_session character varying, p_token_hash character varying) RETURNS boolean
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
BEGIN
    UPDATE registry.eid_flows SET consumed_at = NULL
     WHERE session_id = p_session AND token_hash = p_token_hash
       AND consumed_at IS NOT NULL AND expires_at > clock_timestamp();
    RETURN FOUND;
END
$$;


--
-- Name: eid_rp_pending_get(character varying); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_rp_pending_get(p_session character varying) RETURNS jsonb
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
    SELECT record FROM registry.eid_rp_pending WHERE session_id = p_session AND expires_at > now()
$$;


--
-- Name: eid_rp_pending_put(character varying, jsonb, timestamp with time zone); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.eid_rp_pending_put(p_session character varying, p_record jsonb, p_expires timestamp with time zone) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
DECLARE
    written INTEGER;
BEGIN
    INSERT INTO registry.eid_rp_pending AS existing (session_id, record, expires_at)
    VALUES (p_session, p_record, p_expires)
    ON CONFLICT (session_id) DO UPDATE SET record = EXCLUDED.record, expires_at = EXCLUDED.expires_at
     -- A bound session replaces only a record that is already dead. The
     -- platform path ('none') is outside every policy and is left as it was.
     WHERE coalesce(current_setting('role', true), 'none') = 'none'
        OR existing.expires_at <= now();

    GET DIAGNOSTICS written = ROW_COUNT;
    IF written = 0 THEN
        RAISE EXCEPTION 'eid_rp_pending_put: a session may not replace a live eID record'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
END
$$;


--
-- Name: create_team(uuid, text); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.create_team(p_user_id uuid, p_name text) RETURNS uuid
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    alphabet CONSTANT text := 'abcdefghjkmnpqrstuvwxyz23456789';
    new_slug TEXT;
    new_workspace UUID;
    membership UUID;
    owner_role UUID;
    admin_role UUID;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'create_team: a session may only create a team for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF coalesce(btrim(p_name), '') = '' OR length(btrim(p_name)) > 100 THEN
        RAISE EXCEPTION 'create_team: a name of 1 to 100 characters is required'
            USING ERRCODE = 'invalid_parameter_value';
    END IF;
    LOOP
        SELECT 'team-' || string_agg(substr(alphabet, 1 + floor(random() * 31)::int, 1), '')
          INTO new_slug FROM generate_series(1, 10);
        EXIT WHEN NOT EXISTS (SELECT 1 FROM registry.workspaces t WHERE t.slug = new_slug);
    END LOOP;

    INSERT INTO registry.workspaces (slug, name, founded_by) VALUES (new_slug, btrim(p_name), p_user_id)
    RETURNING id INTO new_workspace;
    INSERT INTO workspace.members (workspace_id, user_id) VALUES (new_workspace, p_user_id)
    RETURNING id INTO membership;

    -- The person who creates a team is its owner (one person, the root_only
    -- permissions) and one of its administrators.
    INSERT INTO workspace.roles (workspace_id, code, name, description, is_system)
    VALUES (new_workspace, 'root', 'Owner', 'The person who created this team; held by one person', TRUE)
    RETURNING id INTO owner_role;
    INSERT INTO workspace.role_permissions (role_id, permission_id)
    SELECT owner_role, p.id FROM registry.permissions p WHERE p.root_only;
    INSERT INTO workspace.member_roles (member_id, role_id) VALUES (membership, owner_role);
    SELECT r.id INTO admin_role FROM workspace.roles r WHERE r.workspace_id = new_workspace AND r.code = 'admin';
    IF admin_role IS NOT NULL THEN
        INSERT INTO workspace.member_roles (member_id, role_id) VALUES (membership, admin_role) ON CONFLICT DO NOTHING;
    END IF;

    INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
    VALUES (new_workspace, p_user_id::text, 'workspace.created', 'workspace', jsonb_build_object('slug', new_slug));

    RETURN new_workspace;
END
$$;


--
-- Name: founded_workspaces(uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.founded_workspaces(p_user_id uuid) RETURNS TABLE(id uuid, name text, slug text, deletion_scheduled_at timestamp with time zone, restorable boolean)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'founded_workspaces: a session asks only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
    SELECT t.id, t.name::text, t.slug::text, t.deletion_scheduled_at,
           t.deletion_scheduled_at IS NOT NULL AND t.suspension_reason = 'deleted by its founder'
      FROM registry.workspaces t
     WHERE t.founded_by = p_user_id AND t.type = 'team'
     ORDER BY t.created_at;
END
$$;


--
-- Name: leave_workspace(uuid, uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.leave_workspace(p_user_id uuid, p_workspace_id uuid) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    membership UUID;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'leave_workspace: a session acts only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- The key access takes for any change to who holds which role here.
    PERFORM pg_advisory_xact_lock(hashtextextended('access.admins:' || p_workspace_id::text, 0));
    SELECT m.id INTO membership FROM workspace.members m
      JOIN registry.workspaces t ON t.id = m.workspace_id AND t.type = 'team'
     WHERE m.workspace_id = p_workspace_id AND m.user_id = p_user_id AND m.active;
    IF membership IS NULL THEN
        RAISE EXCEPTION 'leave_workspace: not a member of that team'
            USING ERRCODE = 'no_data_found';
    END IF;
    IF EXISTS (SELECT 1 FROM workspace.member_roles mr JOIN workspace.roles r ON r.id = mr.role_id
                WHERE mr.member_id = membership AND r.code = 'root') THEN
        RAISE EXCEPTION 'leave_workspace: the owner cannot leave the team'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF EXISTS (SELECT 1 FROM workspace.member_roles mr JOIN workspace.roles r ON r.id = mr.role_id
                WHERE mr.member_id = membership AND r.code = 'admin' AND r.active)
       AND NOT EXISTS (SELECT 1 FROM workspace.members o
                         JOIN workspace.member_roles mr ON mr.member_id = o.id
                         JOIN workspace.roles r ON r.id = mr.role_id AND r.workspace_id = o.workspace_id
                        WHERE o.workspace_id = p_workspace_id AND o.active AND o.id <> membership
                          AND r.code = 'admin' AND r.active) THEN
        RAISE EXCEPTION 'leave_workspace: the team must keep an admin'
            USING ERRCODE = 'object_not_in_prerequisite_state';
    END IF;

    DELETE FROM workspace.member_roles WHERE member_id = membership;
    UPDATE workspace.members SET active = FALSE, deactivated_at = now() WHERE id = membership;
    UPDATE workspace.sessions SET revoked_at = now()
     WHERE user_id = p_user_id AND workspace_id = p_workspace_id AND revoked_at IS NULL;
    INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
    VALUES (p_workspace_id, p_user_id::text, 'access.member.leave', 'member', jsonb_build_object('member_id', membership));
END
$$;


--
-- Name: link_eid_identity(uuid, character varying, character varying, character varying, character varying, character varying, jsonb); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.link_eid_identity(p_user uuid, p_civil_id character varying, p_reg_number character varying, p_user_etsi character varying, p_given_name character varying, p_surname character varying, p_claims jsonb) RETURNS integer
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
DECLARE
    written INTEGER;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'link_eid_identity: a session links an eID only to its own account'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    -- What writeEIDLink writes, word for word: a value eID did not return this
    -- time does not blank the stored one, and claims and user_etsi are always
    -- refreshed. WHERE is the one-citizen rule: it updates the existing row and
    -- never points it at another citizen; 0 rows is Go's ErrEIDAlreadyLinkedToAnotherCitizen.
    INSERT INTO registry.user_eid_identities AS existing
        (user_id, civil_id, reg_number, user_etsi, given_name, surname, claims, last_seen_at)
    VALUES (p_user, NULLIF(p_civil_id, ''), NULLIF(p_reg_number, ''), p_user_etsi,
            NULLIF(p_given_name, ''), NULLIF(p_surname, ''), p_claims, now())
    ON CONFLICT (user_id) DO UPDATE SET
        civil_id     = COALESCE(EXCLUDED.civil_id, existing.civil_id),
        reg_number   = COALESCE(EXCLUDED.reg_number, existing.reg_number),
        user_etsi  = EXCLUDED.user_etsi,
        given_name   = COALESCE(EXCLUDED.given_name, existing.given_name),
        surname      = COALESCE(EXCLUDED.surname, existing.surname),
        claims       = EXCLUDED.claims,
        last_seen_at = now()
      WHERE (existing.user_etsi = EXCLUDED.user_etsi
             OR existing.civil_id = EXCLUDED.civil_id
             OR existing.reg_number = EXCLUDED.reg_number
             OR existing.user_etsi = 'PNOMN-' || EXCLUDED.reg_number)
        AND (existing.civil_id IS NULL OR EXCLUDED.civil_id IS NULL
             OR existing.civil_id = EXCLUDED.civil_id);

    GET DIAGNOSTICS written = ROW_COUNT;
    RETURN written;
END
$$;


--
-- Name: live_notifications(); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.live_notifications() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
BEGIN
    PERFORM registry.live_send('notifications', ARRAY[NEW.user_id]);
    RETURN NULL;
END $$;


--
-- Name: live_recipients(uuid[], uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.live_recipients(p_workspaces uuid[], p_conversation uuid) RETURNS SETOF uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
    SELECT DISTINCT u FROM unnest(registry.live_users_of(coalesce(p_workspaces, '{}'))) AS u WHERE u IS NOT NULL
$$;


--
-- Name: live_send(text, uuid[]); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.live_send(p_topic text, p_users uuid[]) RETURNS void
    LANGUAGE sql
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
    SELECT pg_notify('nexus_live', json_build_object('t', p_topic, 'u', p_users)::text)
    WHERE cardinality(p_users) > 0
$$;


--
-- Name: live_users_of(uuid[]); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.live_users_of(p_workspaces uuid[]) RETURNS uuid[]
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
    SELECT coalesce(array_agg(DISTINCT u), '{}') FROM (
        SELECT t.owner_user_id AS u FROM registry.workspaces t
         WHERE t.id = ANY (p_workspaces) AND t.type = 'personal' AND t.owner_user_id IS NOT NULL
        UNION
        SELECT m.user_id FROM workspace.members m WHERE m.workspace_id = ANY (p_workspaces) AND m.active
    ) x WHERE u IS NOT NULL
$$;


--
-- Name: notify(uuid, text, text, text, jsonb, jsonb, text, boolean); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.notify(p_user_id uuid, p_app_id text, p_key text, p_kind text, p_title jsonb, p_body jsonb, p_link text, p_send_email boolean DEFAULT false) RETURNS boolean
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    session_bound  BOOLEAN := coalesce(current_setting('role', true), 'none') <> 'none';
    session_person UUID    := NULLIF(current_setting('app.current_user', true), '')::uuid;
    session_workspace UUID    := NULLIF(current_setting('app.current_workspace', true), '')::uuid;
    mail           BOOLEAN;
    written        INTEGER;
BEGIN
    IF session_bound AND session_workspace IS NULL AND p_user_id IS DISTINCT FROM session_person THEN
        RAISE EXCEPTION 'notify: a session without a workspace notifies only its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    SELECT coalesce(p_send_email, FALSE)
           AND u.active
           AND (EXISTS (SELECT 1 FROM registry.user_sso_identities i
                         WHERE i.user_id = u.id AND lower(i.email) = lower(u.email)
                           AND i.claims->>'email_verified' = 'true')
                OR EXISTS (SELECT 1 FROM workspace.email_verifications v
                            WHERE lower(v.email) = lower(u.email) AND v.status = 'VERIFIED'))
           AND NOT EXISTS (SELECT 1 FROM registry.notification_email_mutes m
                            WHERE m.user_id = u.id AND m.kind = p_kind)
      INTO mail
      FROM registry.users u WHERE u.id = p_user_id;

    INSERT INTO registry.notifications
        (user_id, sender_workspace_id, app_id, key, kind, title, body, link, email_state, send_email)
    VALUES
        (p_user_id, CASE WHEN session_bound THEN session_workspace END, p_app_id, p_key, p_kind,
         p_title, p_body, coalesce(p_link, ''),
         CASE WHEN coalesce(mail, false) THEN 'pending' ELSE 'none' END, coalesce(p_send_email, FALSE))
    ON CONFLICT (user_id, app_id, key) DO NOTHING;
    GET DIAGNOSTICS written = ROW_COUNT;
    RETURN written > 0;
END
$$;


--
-- Name: oauth2_signing_keys_public(); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.oauth2_signing_keys_public() RETURNS TABLE(kid character varying, algorithm character varying, public_key_pem character varying, active boolean, created_at timestamp with time zone, retired_at timestamp with time zone)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
    SELECT k.kid, k.algorithm, k.public_key_pem, k.active, k.created_at, k.retired_at
      FROM registry.oauth2_signing_keys k
     ORDER BY k.active DESC, k.created_at DESC
$$;


--
-- Name: own_eid_identity(uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.own_eid_identity(p_user uuid) RETURNS TABLE(civil_id character varying, reg_number character varying, user_etsi character varying, document_number character varying, given_name character varying, surname character varying, claims jsonb, linked_at timestamp with time zone, last_seen_at timestamp with time zone)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'own_eid_identity: a session reads only its own eID identity'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    RETURN QUERY
    SELECT i.civil_id::varchar, i.reg_number::varchar, i.user_etsi::varchar, i.document_number::varchar,
           i.given_name::varchar, i.surname::varchar, i.claims, i.linked_at, i.last_seen_at
      FROM registry.user_eid_identities i
     WHERE i.user_id = p_user;
END
$$;


--
-- Name: own_password(uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.own_password(p_user uuid) RETURNS TABLE(password_hash character varying, password_set boolean)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'own_password: a session reads only its own password'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    RETURN QUERY
    SELECT u.password_hash::varchar, u.password_set_at IS NOT NULL
      FROM registry.users u
     WHERE u.id = p_user;
END
$$;


--
-- Name: phone_change_unverifies(); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.phone_change_unverifies() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog'
    AS $$
BEGIN
    IF NEW.phone IS DISTINCT FROM OLD.phone
       AND NEW.phone_verified_at IS NOT DISTINCT FROM OLD.phone_verified_at THEN
        NEW.phone_verified_at := NULL;
    END IF;
    RETURN NEW;
END
$$;


--
-- Name: publish_user_item(uuid, uuid, text, text, text, text, text); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    session_bound  BOOLEAN := coalesce(current_setting('role', true), 'none') <> 'none';
    session_person UUID    := NULLIF(current_setting('app.current_user', true), '')::uuid;
    session_workspace UUID    := NULLIF(current_setting('app.current_workspace', true), '')::uuid;
    written        INTEGER;
BEGIN
    IF p_user_id IS NULL THEN
        RAISE EXCEPTION 'publish_user_item: a person is required'
            USING ERRCODE = 'null_value_not_allowed';
    END IF;
    IF coalesce(p_source_app, '') = '' OR coalesce(p_source_ref, '') = '' THEN
        RAISE EXCEPTION 'publish_user_item: source_app and source_ref are required'
            USING ERRCODE = 'null_value_not_allowed';
    END IF;

    -- (a) a person writing their own list, or (b) a workspace writing in
    -- its own name or in nobody's. See the header for why (b) does not narrow
    -- the person.
    IF session_bound
       AND p_user_id IS DISTINCT FROM session_person
       AND NOT (session_workspace IS NOT NULL
                AND (p_provider_workspace_id IS NULL OR p_provider_workspace_id = session_workspace)) THEN
        RAISE EXCEPTION 'publish_user_item: a session publishes to its own person or in its own workspace''s name'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    INSERT INTO registry.user_items AS existing
        (user_id, provider_workspace_id, source_app, source_ref, code, status, answer)
    VALUES
        (p_user_id, p_provider_workspace_id, p_source_app, p_source_ref, p_code, p_status, coalesce(p_answer, ''))
    ON CONFLICT (user_id, source_app, source_ref) DO UPDATE
       SET code       = EXCLUDED.code,
           status     = EXCLUDED.status,
           answer     = EXCLUDED.answer,
           provider_workspace_id = EXCLUDED.provider_workspace_id,
           updated_at = NOW()
     -- An item another workspace already answers for is not rewritten
     -- under a second name. One nobody has picked up (NULL) may be.
     WHERE NOT session_bound
        OR existing.provider_workspace_id IS NULL
        OR existing.provider_workspace_id = EXCLUDED.provider_workspace_id;

    GET DIAGNOSTICS written = ROW_COUNT;
    IF written = 0 THEN
        RAISE EXCEPTION 'publish_user_item: that item belongs to another workspace'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
END
$$;


--
-- Name: publish_user_item(uuid, uuid, text, text, text, text, text, text, text); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text, p_screen text, p_decide text) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    session_bound  BOOLEAN := coalesce(current_setting('role', true), 'none') <> 'none';
    session_person UUID    := NULLIF(current_setting('app.current_user', true), '')::uuid;
    session_workspace UUID    := NULLIF(current_setting('app.current_workspace', true), '')::uuid;
    written        INTEGER;
BEGIN
    IF p_user_id IS NULL THEN
        RAISE EXCEPTION 'publish_user_item: a person is required'
            USING ERRCODE = 'null_value_not_allowed';
    END IF;
    IF coalesce(p_source_app, '') = '' OR coalesce(p_source_ref, '') = '' THEN
        RAISE EXCEPTION 'publish_user_item: source_app and source_ref are required'
            USING ERRCODE = 'null_value_not_allowed';
    END IF;

    -- (a) a person writing their own list, or (b) a workspace writing in
    -- its own name or in nobody's. See the header for why (b) does not narrow
    -- the person.
    IF session_bound
       AND p_user_id IS DISTINCT FROM session_person
       AND NOT (session_workspace IS NOT NULL
                AND (p_provider_workspace_id IS NULL OR p_provider_workspace_id = session_workspace)) THEN
        RAISE EXCEPTION 'publish_user_item: a session publishes to its own person or in its own workspace''s name'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    INSERT INTO registry.user_items AS existing
        (user_id, provider_workspace_id, source_app, source_ref, code, status, answer, screen, decide)
    VALUES
        (p_user_id, p_provider_workspace_id, p_source_app, p_source_ref, p_code, p_status, coalesce(p_answer, ''),
         coalesce(p_screen, ''), coalesce(p_decide, ''))
    ON CONFLICT (user_id, source_app, source_ref) DO UPDATE
       SET code       = EXCLUDED.code,
           status     = EXCLUDED.status,
           answer     = EXCLUDED.answer,
           screen     = EXCLUDED.screen,
           decide     = EXCLUDED.decide,
           provider_workspace_id = EXCLUDED.provider_workspace_id,
           updated_at = NOW()
     -- An item another workspace already answers for is not rewritten
     -- under a second name. One nobody has picked up (NULL) may be.
     WHERE NOT session_bound
        OR existing.provider_workspace_id IS NULL
        OR existing.provider_workspace_id = EXCLUDED.provider_workspace_id;

    GET DIAGNOSTICS written = ROW_COUNT;
    IF written = 0 THEN
        RAISE EXCEPTION 'publish_user_item: that item belongs to another workspace'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
END
$$;


--
-- Name: root_stays_root(); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.root_stays_root() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.root THEN
            RAISE EXCEPTION 'the developer workspace cannot be deleted'
                USING ERRCODE = 'check_violation', HINT = 'root_workspace';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.root IS DISTINCT FROM OLD.root
       OR (NEW.root AND (NEW.suspended_at IS NOT NULL OR NEW.deletion_scheduled_at IS NOT NULL)) THEN
        RAISE EXCEPTION 'the developer workspace stays the root, and is never suspended or deleted'
            USING ERRCODE = 'check_violation', HINT = 'root_workspace';
    END IF;
    RETURN NEW;
END
$$;


--
-- Name: schedule_account_deletion(uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.schedule_account_deletion(p_user_id uuid) RETURNS timestamp with time zone
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
DECLARE
    due TIMESTAMPTZ;
    held TEXT;
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_user_id IS DISTINCT FROM NULLIF(current_setting('app.current_user', true), '')::uuid THEN
        RAISE EXCEPTION 'schedule_account_deletion: a session acts only for its own person'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    -- A workspace whose only admin or root (not transferable) this is, and
    -- which is not scheduled for deletion.
    SELECT string_agg(DISTINCT t.name, ', ' ORDER BY t.name) INTO held
      FROM registry.workspaces t
      JOIN workspace.members m ON m.workspace_id = t.id AND m.user_id = p_user_id AND m.active
      JOIN workspace.member_roles mr ON mr.member_id = m.id
      JOIN workspace.roles r ON r.id = mr.role_id AND r.code IN ('admin', 'root')
     WHERE t.type = 'team' AND t.deletion_scheduled_at IS NULL
       AND (r.code = 'root' OR NOT EXISTS (
           SELECT 1 FROM workspace.members o
             JOIN workspace.member_roles omr ON omr.member_id = o.id
             JOIN workspace.roles orr ON orr.id = omr.role_id AND orr.code = 'admin'
            WHERE o.workspace_id = t.id AND o.user_id <> p_user_id AND o.active));
    IF held IS NOT NULL THEN
        RAISE EXCEPTION 'schedule_account_deletion: the only admin of %', held
            USING ERRCODE = 'object_not_in_prerequisite_state', HINT = held;
    END IF;

    UPDATE registry.users SET deletion_scheduled_at = NOW() + INTERVAL '30 days'
     WHERE id = p_user_id RETURNING deletion_scheduled_at INTO due;
    UPDATE workspace.sessions SET revoked_at = NOW()
     WHERE user_id = p_user_id AND revoked_at IS NULL;
    RETURN due;
END
$$;


--
-- Name: schedule_workspace_deletion(uuid, uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) RETURNS timestamp with time zone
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


--
-- Name: sign_in_keeps_the_account(); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.sign_in_keeps_the_account() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'pg_temp'
    AS $$
BEGIN
    UPDATE registry.users SET deletion_scheduled_at = NULL
     WHERE id = NEW.user_id AND deletion_scheduled_at IS NOT NULL;
    RETURN NULL;
END
$$;


--
-- Name: workspace_inbox(uuid); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.workspace_inbox(p_workspace uuid) RETURNS TABLE(id uuid, source_app text, source_ref text, code text, status text, answer text, updated_at timestamp with time zone, requester_name text, requester_email text, screen text, decide text)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_workspace IS DISTINCT FROM NULLIF(current_setting('app.current_workspace', true), '')::uuid THEN
        RAISE EXCEPTION 'workspace_inbox: a session reads only the workspace it acts in'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
    SELECT i.id, i.source_app::text, i.source_ref::text, i.code::text, i.status::text, i.answer::text, i.updated_at,
           u.name::text, u.email::text, i.screen::text, i.decide::text
      FROM registry.user_items i
      JOIN registry.users u ON u.id = i.user_id
     WHERE i.provider_workspace_id = p_workspace
     ORDER BY i.updated_at DESC
     LIMIT 500;
END
$$;


--
-- Name: workspace_outbox(uuid, text); Type: FUNCTION; Schema: registry; Owner: -
--

CREATE FUNCTION registry.workspace_outbox(p_workspace uuid, p_locale text) RETURNS TABLE(id uuid, app_id text, title text, link text, created_at timestamp with time zone, read_at timestamp with time zone, recipient_name text, recipient_email text)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
BEGIN
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND p_workspace IS DISTINCT FROM NULLIF(current_setting('app.current_workspace', true), '')::uuid THEN
        RAISE EXCEPTION 'workspace_outbox: a session reads only the workspace it acts in'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN QUERY
    SELECT n.id, n.app_id::text, coalesce(n.title->>p_locale, n.title->>'mn'), n.link::text, n.created_at, n.read_at,
           u.name::text, u.email::text
      FROM registry.notifications n
      JOIN registry.users u ON u.id = n.user_id
     WHERE n.sender_workspace_id = p_workspace AND (n.kind = 'ask' OR n.kind LIKE 'ask.%')
     ORDER BY n.created_at DESC
     LIMIT 500;
END
$$;


--
-- Name: administers_workspace(uuid, uuid); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.administers_workspace(p_workspace uuid, p_user uuid) RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'registry', 'workspace', 'pg_temp'
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM workspace.members m
         WHERE m.workspace_id = p_workspace AND m.user_id = p_user AND m.active
           AND EXISTS (SELECT 1 FROM workspace.member_roles mr
                         JOIN workspace.roles r ON r.id = mr.role_id
                        WHERE mr.member_id = m.id AND r.workspace_id = m.workspace_id
                          AND r.code = 'admin' AND r.active))
$$;


--
-- Name: audit_chain_verify(uuid); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.audit_chain_verify(p_workspace uuid) RETURNS TABLE(event_id uuid, chain_seq bigint, reason character varying)
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    SET row_security TO 'off'
    AS $$
DECLARE
    r         record;
    want_seq  bigint := 1;
    want_prev bytea  := NULL;
BEGIN
    FOR r IN
        SELECT a.id, a.workspace_id, a.user_id, a.action, a.resource, a.details,
               a.created_at, a.chain_seq AS seq, a.prev_hash, a.hash
          FROM workspace.audit_events a
         WHERE a.workspace_id IS NOT DISTINCT FROM p_workspace AND a.chain_seq IS NOT NULL
         ORDER BY a.chain_seq
    LOOP
        IF r.seq <> want_seq THEN
            event_id := r.id; chain_seq := r.seq; reason := 'sequence gap';
            RETURN NEXT; RETURN;
        END IF;
        IF r.prev_hash IS DISTINCT FROM want_prev THEN
            event_id := r.id; chain_seq := r.seq; reason := 'previous hash mismatch';
            RETURN NEXT; RETURN;
        END IF;
        IF r.hash IS DISTINCT FROM workspace.audit_event_digest(r.prev_hash, r.id, r.workspace_id,
               r.user_id, r.action, r.resource, r.details, r.created_at, r.seq) THEN
            event_id := r.id; chain_seq := r.seq; reason := 'hash mismatch';
            RETURN NEXT; RETURN;
        END IF;
        want_seq  := r.seq + 1;
        want_prev := r.hash;
    END LOOP;
END;
$$;


--
-- Name: audit_event_digest(bytea, uuid, uuid, character varying, character varying, character varying, jsonb, timestamp with time zone, bigint); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.audit_event_digest(p_prev bytea, p_id uuid, p_workspace uuid, p_user character varying, p_action character varying, p_resource character varying, p_details jsonb, p_created timestamp with time zone, p_seq bigint) RETURNS bytea
    LANGUAGE sql STABLE
    SET search_path TO 'pg_catalog', 'public'
    AS $$
    SELECT sha256(coalesce(p_prev, '\x'::bytea) || convert_to(jsonb_build_array(
        p_id::text, p_workspace::text, p_user, p_action, p_resource, p_details,
        to_char(p_created AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
        p_seq::text)::text, 'UTF8'))
$$;


--
-- Name: audit_events_chain(); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.audit_events_chain() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    SET row_security TO 'off'
    AS $$
DECLARE
    last_seq  bigint;
    last_hash bytea;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended(
        'workspace.audit_events:' || coalesce(NEW.workspace_id::text, 'platform'), 0));

    IF NEW.workspace_id IS NULL THEN
        SELECT chain_seq, hash INTO last_seq, last_hash
          FROM workspace.audit_events
         WHERE workspace_id IS NULL AND chain_seq IS NOT NULL
         ORDER BY chain_seq DESC LIMIT 1;
    ELSE
        SELECT chain_seq, hash INTO last_seq, last_hash
          FROM workspace.audit_events
         WHERE workspace_id = NEW.workspace_id AND chain_seq IS NOT NULL
         ORDER BY chain_seq DESC LIMIT 1;
    END IF;

    NEW.chain_seq  := coalesce(last_seq, 0) + 1;
    NEW.prev_hash  := last_hash;
    NEW.created_at := clock_timestamp();
    NEW.hash := workspace.audit_event_digest(NEW.prev_hash, NEW.id, NEW.workspace_id, NEW.user_id,
        NEW.action, NEW.resource, NEW.details, NEW.created_at, NEW.chain_seq);
    RETURN NEW;
END;
$$;


--
-- Name: audit_events_is_append_only(); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.audit_events_is_append_only() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'public'
    AS $$
BEGIN
    IF TG_OP = 'DELETE' AND OLD.workspace_id IS NOT NULL
       AND NOT workspace.audit_events_workspace_exists(OLD.workspace_id) THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'audit_events is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;


--
-- Name: audit_events_workspace_exists(uuid); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.audit_events_workspace_exists(p_workspace uuid) RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'public', 'pg_temp'
    SET row_security TO 'off'
    AS $$
    SELECT EXISTS (SELECT 1 FROM registry.workspaces WHERE id = p_workspace)
$$;


--
-- Name: files_are_append_only(); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.files_are_append_only() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path TO 'pg_catalog', 'public'
    AS $$
BEGIN
    IF TG_OP = 'DELETE' AND NOT workspace.audit_events_workspace_exists(OLD.workspace_id) THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'workspace.files is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;


--
-- Name: one_root_per_workspace(); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.one_root_per_workspace() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'workspace', 'pg_temp'
    AS $$
BEGIN
    -- DEFINER: it has to see other members' rows, which are behind RLS.
    IF NOT EXISTS (SELECT 1 FROM workspace.roles WHERE id = NEW.role_id AND code = 'root') THEN
        RETURN NEW;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtext('one_root_per_workspace:' || NEW.role_id::text));
    IF EXISTS (SELECT 1 FROM workspace.member_roles
                WHERE role_id = NEW.role_id AND member_id <> NEW.member_id) THEN
        RAISE EXCEPTION 'a workspace has one root'
            USING ERRCODE = 'unique_violation', HINT = 'root';
    END IF;
    RETURN NEW;
END
$$;


--
-- Name: revoke_member_invitations_of(uuid); Type: FUNCTION; Schema: workspace; Owner: -
--

CREATE FUNCTION workspace.revoke_member_invitations_of(p_member uuid) RETURNS integer
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    v_workspace uuid;
    v_user   uuid;
    v_count  integer;
BEGIN
    SELECT m.workspace_id, m.user_id INTO v_workspace, v_user
      FROM workspace.members m
     WHERE m.id = p_member AND NOT m.active;
    IF v_workspace IS NULL THEN
        RETURN 0;
    END IF;
    IF coalesce(current_setting('role', true), 'none') <> 'none'
       AND v_workspace IS DISTINCT FROM NULLIF(current_setting('app.current_workspace', true), '')::uuid THEN
        RAISE EXCEPTION 'revoke_member_invitations_of: a session revokes invitations only in its own workspace'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    UPDATE workspace.member_invitations i SET revoked_at = now()
     WHERE i.workspace_id = v_workspace
       AND i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.declined_at IS NULL
       AND i.email = (SELECT lower(btrim(u.email)) FROM registry.users u WHERE u.id = v_user);
    GET DIAGNOSTICS v_count = ROW_COUNT;
    RETURN v_count;
END
$$;


--
-- Name: module_jobs; Type: TABLE; Schema: platform; Owner: -
--

CREATE TABLE platform.module_jobs (
    job character varying(160) NOT NULL,
    last_started_at timestamp with time zone NOT NULL,
    last_finished_at timestamp with time zone,
    last_status character varying(16) NOT NULL,
    last_error character varying(2000) DEFAULT ''::character varying NOT NULL,
    last_duration_ms bigint DEFAULT 0 NOT NULL,
    CONSTRAINT module_jobs_status_known CHECK (((last_status)::text = ANY (ARRAY[('RUNNING'::character varying)::text, ('OK'::character varying)::text, ('FAILED'::character varying)::text, ('TIMEOUT'::character varying)::text, ('PANIC'::character varying)::text])))
);


--
-- Name: packages; Type: TABLE; Schema: platform; Owner: -
--

CREATE TABLE platform.packages (
    app_id character varying(255) NOT NULL,
    slug character varying(64) NOT NULL,
    wanted boolean DEFAULT true NOT NULL,
    desired_version character varying(64) NOT NULL,
    desired_manifest jsonb NOT NULL,
    approved_version character varying(64) DEFAULT ''::character varying NOT NULL,
    running_version character varying(64) DEFAULT ''::character varying NOT NULL,
    running_image character varying(512) DEFAULT ''::character varying NOT NULL,
    endpoint character varying(512) DEFAULT ''::character varying NOT NULL,
    status character varying(16) DEFAULT 'PENDING'::character varying NOT NULL,
    failed_version character varying(64) DEFAULT ''::character varying NOT NULL,
    last_error character varying(2000) DEFAULT ''::character varying NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT packages_status_known CHECK (((status)::text = ANY (ARRAY[('PENDING'::character varying)::text, ('RUNNING'::character varying)::text, ('HELD'::character varying)::text, ('FAILED'::character varying)::text, ('STOPPED'::character varying)::text])))
);


--
-- Name: platform_credentials; Type: TABLE; Schema: platform; Owner: -
--

CREATE TABLE platform.platform_credentials (
    name character varying(128) NOT NULL,
    ciphertext bytea NOT NULL,
    hint character varying(200) DEFAULT ''::text NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: platform_settings_history; Type: TABLE; Schema: platform; Owner: -
--

CREATE TABLE platform.platform_settings_history (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    key character varying(200) NOT NULL,
    previous_value character varying(8192),
    new_value character varying(8192) NOT NULL,
    reason character varying(4000) DEFAULT ''::text NOT NULL,
    changed_by uuid,
    changed_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: announcements; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.announcements (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid,
    kind character varying(32) DEFAULT 'info'::text NOT NULL,
    title character varying(200) NOT NULL,
    body character varying(20000) DEFAULT ''::text NOT NULL,
    starts_at timestamp with time zone DEFAULT now() NOT NULL,
    ends_at timestamp with time zone,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT announcements_kind_check CHECK (((kind)::text = ANY (ARRAY['info'::text, 'warning'::text, 'maintenance'::text])))
);

ALTER TABLE ONLY registry.announcements FORCE ROW LEVEL SECURITY;


--
-- Name: app_audience; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.app_audience (
    app_id character varying(128) NOT NULL,
    workspace_ids uuid[] DEFAULT '{}'::uuid[] NOT NULL,
    user_ids uuid[] DEFAULT '{}'::uuid[] NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: app_versions; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.app_versions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    app_id character varying(128) NOT NULL,
    version character varying(32) NOT NULL,
    platform_constraint character varying(128) DEFAULT '>=0.1.0'::character varying NOT NULL,
    manifest jsonb NOT NULL,
    package_url character varying(2048),
    package_sha256 character varying(128),
    published_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: apps; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.apps (
    id character varying(128) NOT NULL,
    slug character varying(64) NOT NULL,
    name character varying(255) NOT NULL,
    description character varying(4000) DEFAULT ''::text NOT NULL,
    icon_url character varying(2048) DEFAULT ''::text NOT NULL,
    category character varying(64) DEFAULT 'General'::character varying NOT NULL,
    visibility character varying(32) DEFAULT 'public'::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: core_apps; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.core_apps (
    app_id character varying(128) NOT NULL,
    added_by uuid,
    added_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: countries; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.countries (
    code character(3) NOT NULL,
    alpha2 character(2) NOT NULL,
    name_mn character varying(128) NOT NULL,
    name_en character varying(128) NOT NULL,
    CONSTRAINT countries_alpha2_check CHECK ((alpha2 ~ '^[A-Z]{2}$'::text)),
    CONSTRAINT countries_code_check CHECK ((code ~ '^[A-Z]{3}$'::text))
);


--
-- Name: eid_flows; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.eid_flows (
    session_id character varying(64) NOT NULL,
    token_hash character varying(64) NOT NULL,
    consumed_at timestamp with time zone,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_user uuid,
    finished_workspace uuid,
    finished_challenge character varying(256)
);


--
-- Name: eid_rp_pending; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.eid_rp_pending (
    session_id character varying(64) NOT NULL,
    record jsonb NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: eid_sign_state; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.eid_sign_state (
    key character varying(200) NOT NULL,
    value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT eid_sign_state_value_size CHECK ((octet_length(value) <= 16777216))
);


--
-- Name: feature_flag_overrides; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.feature_flag_overrides (
    flag_key character varying(200) NOT NULL,
    workspace_id uuid NOT NULL,
    enabled boolean NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY registry.feature_flag_overrides FORCE ROW LEVEL SECURITY;


--
-- Name: feature_flags; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.feature_flags (
    key character varying(200) NOT NULL,
    description character varying(4000) DEFAULT ''::text NOT NULL,
    owner character varying(200) DEFAULT ''::text NOT NULL,
    kind character varying(32) DEFAULT 'release'::text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    rollout integer DEFAULT 100 NOT NULL,
    expires_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT feature_flags_kind_check CHECK (((kind)::text = ANY (ARRAY['release'::text, 'kill_switch'::text, 'experiment'::text]))),
    CONSTRAINT feature_flags_rollout_check CHECK (((rollout >= 0) AND (rollout <= 100)))
);


--
-- Name: identity_binding_sessions; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.identity_binding_sessions (
    token_hash character(64) NOT NULL,
    issuer character varying(255) NOT NULL,
    subject character varying(255) NOT NULL,
    email character varying(320),
    name character varying(200),
    claims jsonb DEFAULT '{}'::jsonb NOT NULL,
    consented_at timestamp with time zone,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: local_apps; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.local_apps (
    app_id character varying(128) NOT NULL,
    added_by uuid,
    added_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: login_challenges; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.login_challenges (
    token_hash character varying(64) NOT NULL,
    user_id uuid NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: notification_email_mutes; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.notification_email_mutes (
    user_id uuid NOT NULL,
    kind character varying(64) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY registry.notification_email_mutes FORCE ROW LEVEL SECURITY;


--
-- Name: notifications; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.notifications (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    sender_workspace_id uuid,
    app_id character varying(64) NOT NULL,
    key character varying(200) NOT NULL,
    kind character varying(64) NOT NULL,
    title jsonb NOT NULL,
    body jsonb NOT NULL,
    link character varying(2048) DEFAULT ''::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    read_at timestamp with time zone,
    email_state character varying(16) DEFAULT 'none'::character varying NOT NULL,
    email_sent_at timestamp with time zone,
    send_email boolean DEFAULT false NOT NULL,
    CONSTRAINT notifications_body_check CHECK (((body ? 'mn'::text) AND (length((body)::text) <= 60000))),
    CONSTRAINT notifications_email_state_check CHECK (((email_state)::text = ANY (ARRAY[('none'::character varying)::text, ('pending'::character varying)::text, ('claimed'::character varying)::text, ('sent'::character varying)::text, ('failed'::character varying)::text]))),
    CONSTRAINT notifications_link_check CHECK ((((link)::text = ''::text) OR (((link)::text ~~ '/%'::text) AND ((link)::text !~~ '//%'::text) AND (POSITION(('\'::text) IN (link)) = 0)))),
    CONSTRAINT notifications_title_check CHECK (((title ? 'mn'::text) AND (length((title)::text) <= 8000)))
);

ALTER TABLE ONLY registry.notifications FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_signing_keys; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.oauth2_signing_keys (
    kid character varying(64) NOT NULL,
    algorithm character varying(16) DEFAULT 'RS256'::character varying NOT NULL,
    private_key_pem character varying(8192) NOT NULL,
    public_key_pem character varying(8192) NOT NULL,
    active boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    retired_at timestamp with time zone
);


--
-- Name: passkey_ceremonies; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.passkey_ceremonies (
    token_hash character varying(64) NOT NULL,
    user_id uuid,
    purpose character varying(16) NOT NULL,
    session jsonb NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone,
    CONSTRAINT passkey_ceremonies_purpose_check CHECK (((purpose)::text = ANY (ARRAY[('register'::character varying)::text, ('login'::character varying)::text])))
);


--
-- Name: permissions; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.permissions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    code character varying(128) NOT NULL,
    name character varying(255) NOT NULL,
    description character varying(4000) DEFAULT ''::text NOT NULL,
    root_only boolean DEFAULT false NOT NULL
);


--
-- Name: phone_codes; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.phone_codes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    phone character varying(16) NOT NULL,
    code_hash character varying(64) NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone
);

ALTER TABLE ONLY registry.phone_codes FORCE ROW LEVEL SECURITY;


--
-- Name: platform_settings; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.platform_settings (
    key character varying(200) NOT NULL,
    value character varying(8192) NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: usage_events; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.usage_events (
    workspace_id uuid NOT NULL,
    day date NOT NULL,
    metric character varying(100) NOT NULL,
    value bigint DEFAULT 0 NOT NULL,
    recorded_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY registry.usage_events FORCE ROW LEVEL SECURITY;


--
-- Name: user_connectors; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_connectors (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    catalog character varying(40),
    name character varying(100) NOT NULL,
    url character varying(500) NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    token bytea,
    refresh_token bytea,
    token_expires_at timestamp with time zone,
    client_id character varying(255),
    client_secret bytea,
    token_endpoint character varying(500),
    oauth_state character varying(64),
    oauth_verifier bytea,
    redirect_uri character varying(500),
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT user_connectors_name_check CHECK ((length(btrim((name)::text)) > 0)),
    CONSTRAINT user_connectors_url_check CHECK (((url)::text ~ '^https://'::text))
);

ALTER TABLE ONLY registry.user_connectors FORCE ROW LEVEL SECURITY;


--
-- Name: user_eid_identities; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_eid_identities (
    user_id uuid NOT NULL,
    civil_id character varying(32),
    reg_number character varying(32),
    user_etsi character varying(64) NOT NULL,
    document_number character varying(64),
    given_name character varying(255),
    surname character varying(255),
    linked_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    claims jsonb DEFAULT '{}'::jsonb NOT NULL
);

ALTER TABLE ONLY registry.user_eid_identities FORCE ROW LEVEL SECURITY;


--
-- Name: user_items; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    provider_workspace_id uuid,
    source_app character varying(200) NOT NULL,
    source_ref character varying(200) NOT NULL,
    code character varying(200) NOT NULL,
    status character varying(32) NOT NULL,
    answer character varying(2000) DEFAULT ''::text NOT NULL,
    opened_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    user_id uuid NOT NULL,
    screen character varying(255) DEFAULT ''::character varying NOT NULL,
    decide character varying(255) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT user_items_answer_is_not_a_document CHECK ((length((answer)::text) <= 2000)),
    CONSTRAINT user_items_decide_is_a_site_path CHECK ((((decide)::text = ''::text) OR (((decide)::text ~~ '/api/%'::text) AND ((decide)::text !~~ '//%'::text)))),
    CONSTRAINT user_items_screen_is_a_site_path CHECK ((((screen)::text = ''::text) OR (((screen)::text ~~ '/%'::text) AND ((screen)::text !~~ '//%'::text))))
);

ALTER TABLE ONLY registry.user_items FORCE ROW LEVEL SECURITY;


--
-- Name: user_passkeys; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_passkeys (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    credential_id bytea NOT NULL,
    credential jsonb NOT NULL,
    name character varying(64) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone
);


--
-- Name: user_received; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_received (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    source character varying(100) NOT NULL,
    title character varying(200) NOT NULL,
    body character varying(200000) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    read_at timestamp with time zone,
    CONSTRAINT user_received_title_check CHECK ((length(btrim((title)::text)) > 0))
);

ALTER TABLE ONLY registry.user_received FORCE ROW LEVEL SECURITY;


--
-- Name: user_recovery_codes; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_recovery_codes (
    user_id uuid NOT NULL,
    code_hash character varying(64) NOT NULL,
    used_at timestamp with time zone
);


--
-- Name: user_skills; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_skills (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    builtin character varying(40),
    name character varying(100) NOT NULL,
    instructions character varying(20000) DEFAULT ''::character varying NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    description character varying(500) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT user_skills_name_check CHECK ((length(btrim((name)::text)) > 0))
);

ALTER TABLE ONLY registry.user_skills FORCE ROW LEVEL SECURITY;


--
-- Name: user_sso_identities; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_sso_identities (
    user_id uuid NOT NULL,
    issuer character varying(255) NOT NULL,
    subject character varying(255) NOT NULL,
    email character varying(320),
    name character varying(200),
    linked_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    claims jsonb DEFAULT '{}'::jsonb NOT NULL
);

ALTER TABLE ONLY registry.user_sso_identities FORCE ROW LEVEL SECURITY;


--
-- Name: user_totp; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.user_totp (
    user_id uuid NOT NULL,
    secret character varying(128) NOT NULL,
    confirmed_at timestamp with time zone,
    last_step bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: users; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    email character varying(255) NOT NULL,
    password_hash character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    is_admin boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    failed_login_attempts integer DEFAULT 0 NOT NULL,
    locked_until timestamp with time zone,
    phone character varying(64) DEFAULT ''::character varying NOT NULL,
    locale character varying(8) DEFAULT ''::character varying NOT NULL,
    timezone character varying(64) DEFAULT ''::character varying NOT NULL,
    active boolean DEFAULT true NOT NULL,
    ge_id bigint,
    username character varying(32),
    password_set_at timestamp with time zone,
    deletion_scheduled_at timestamp with time zone,
    phone_verified_at timestamp with time zone,
    CONSTRAINT users_failed_login_attempts_nonnegative CHECK ((failed_login_attempts >= 0)),
    CONSTRAINT users_username_shape CHECK (((username IS NULL) OR ((username)::text ~ '^[a-z0-9][a-z0-9._-]{2,31}$'::text)))
);

ALTER TABLE ONLY registry.users FORCE ROW LEVEL SECURITY;


--
-- Name: workspace_app_access; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.workspace_app_access (
    workspace_id uuid NOT NULL,
    app_ids character varying(255)[] DEFAULT '{}'::character varying[] NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by character varying(255) DEFAULT ''::character varying NOT NULL
);

ALTER TABLE ONLY registry.workspace_app_access FORCE ROW LEVEL SECURITY;


--
-- Name: workspace_quotas; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.workspace_quotas (
    workspace_id uuid NOT NULL,
    max_users integer,
    max_storage_mb integer,
    max_ai_calls_monthly integer,
    enforcement character varying(32) DEFAULT 'soft'::text NOT NULL,
    updated_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT workspace_quotas_enforcement_check CHECK (((enforcement)::text = ANY (ARRAY['soft'::text, 'hard'::text]))),
    CONSTRAINT workspace_quotas_max_ai_calls_monthly_check CHECK (((max_ai_calls_monthly IS NULL) OR (max_ai_calls_monthly >= 0))),
    CONSTRAINT workspace_quotas_max_storage_mb_check CHECK (((max_storage_mb IS NULL) OR (max_storage_mb >= 0))),
    CONSTRAINT workspace_quotas_max_users_check CHECK (((max_users IS NULL) OR (max_users >= 0)))
);

ALTER TABLE ONLY registry.workspace_quotas FORCE ROW LEVEL SECURITY;


--
-- Name: workspaces; Type: TABLE; Schema: registry; Owner: -
--

CREATE TABLE registry.workspaces (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    slug character varying(64) NOT NULL,
    name character varying(255) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    suspended_at timestamp with time zone,
    suspension_reason character varying(200) DEFAULT ''::text NOT NULL,
    deletion_scheduled_at timestamp with time zone,
    maintenance_at timestamp with time zone,
    maintenance_message character varying(200) DEFAULT ''::text NOT NULL,
    type character varying(32) DEFAULT 'team'::text NOT NULL,
    owner_user_id uuid,
    founded_by uuid,
    landing_app character varying(255),
    root boolean DEFAULT false NOT NULL,
    CONSTRAINT workspaces_home_has_an_owner CHECK ((((type)::text = 'personal'::text) = (owner_user_id IS NOT NULL))),
    CONSTRAINT workspaces_root_is_a_team CHECK (((NOT root) OR ((type)::text = 'team'::text))),
    CONSTRAINT workspaces_type_known CHECK (((type)::text = ANY (ARRAY['team'::text, 'personal'::text])))
);

ALTER TABLE ONLY registry.workspaces FORCE ROW LEVEL SECURITY;


--
-- Name: access_change_events; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.access_change_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    actor_user_id uuid,
    action character varying(96) NOT NULL,
    resource_type character varying(64) NOT NULL,
    resource_id uuid,
    before_state jsonb,
    after_state jsonb,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.access_change_events FORCE ROW LEVEL SECURITY;


--
-- Name: ai_knowledge; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.ai_knowledge (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid,
    title character varying(255) NOT NULL,
    content character varying(100000) NOT NULL,
    source_url character varying(2048) DEFAULT ''::text NOT NULL,
    embedding jsonb,
    embedding_model character varying(128) DEFAULT ''::character varying NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.ai_knowledge FORCE ROW LEVEL SECURITY;


--
-- Name: ai_prompts; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.ai_prompts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid,
    prompt_key character varying(64) NOT NULL,
    content character varying(20000) NOT NULL,
    active boolean DEFAULT true NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.ai_prompts FORCE ROW LEVEL SECURITY;


--
-- Name: app_installations; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.app_installations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    app_id character varying(128) NOT NULL,
    installed_version character varying(32) NOT NULL,
    status character varying(32) DEFAULT 'installed'::character varying NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    installed_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    auto_update boolean DEFAULT true NOT NULL,
    pinned_version character varying(32)
);

ALTER TABLE ONLY workspace.app_installations FORCE ROW LEVEL SECURITY;


--
-- Name: audit_events; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.audit_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid,
    user_id character varying(64),
    action character varying(100) NOT NULL,
    resource character varying(200) NOT NULL,
    details jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    chain_seq bigint,
    prev_hash bytea,
    hash bytea,
    CONSTRAINT audit_events_hash_is_sha256 CHECK (((hash IS NULL) OR (octet_length(hash) = 32))),
    CONSTRAINT audit_events_prev_hash_is_sha256 CHECK (((prev_hash IS NULL) OR (octet_length(prev_hash) = 32)))
);

ALTER TABLE ONLY workspace.audit_events FORCE ROW LEVEL SECURITY;


--
-- Name: conversation_shares; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.conversation_shares (
    conversation_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    token_hash character varying(64) NOT NULL,
    title character varying(200) DEFAULT ''::character varying NOT NULL,
    messages jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT conversation_shares_messages_check CHECK ((jsonb_typeof(messages) = 'array'::text))
);

ALTER TABLE ONLY workspace.conversation_shares FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE conversation_shares; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.conversation_shares IS 'A read-only snapshot of one branch of a member''s conversation, opened by a signed-in person who holds the link (only its SHA-256 is kept).';


--
-- Name: conversations; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.conversations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    title character varying(200) DEFAULT ''::character varying NOT NULL,
    pinned boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    archived boolean DEFAULT false NOT NULL,
    expires_at timestamp with time zone
);

ALTER TABLE ONLY workspace.conversations FORCE ROW LEVEL SECURITY;


--
-- Name: COLUMN conversations.expires_at; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON COLUMN workspace.conversations.expires_at IS 'A temporary conversation: unlisted, and deleted by the chat sweep once this has passed. NULL keeps it.';


--
-- Name: email_verifications; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.email_verifications (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    source character varying(128) DEFAULT ''::character varying NOT NULL,
    purpose character varying(64) DEFAULT ''::character varying NOT NULL,
    email character varying(320) NOT NULL,
    token_hash character(64) NOT NULL,
    redirect_url character varying(2048) DEFAULT ''::text NOT NULL,
    status character varying(16) DEFAULT 'PENDING'::character varying NOT NULL,
    requested_ip character varying(64) DEFAULT ''::character varying NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    verified_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    provider_request_id character varying(128),
    attempts integer DEFAULT 0 NOT NULL,
    user_id uuid,
    CONSTRAINT email_verifications_status_known CHECK (((status)::text = ANY (ARRAY[('PENDING'::character varying)::text, ('VERIFIED'::character varying)::text, ('EXPIRED'::character varying)::text])))
);

ALTER TABLE ONLY workspace.email_verifications FORCE ROW LEVEL SECURITY;


--
-- Name: COLUMN email_verifications.token_hash; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON COLUMN workspace.email_verifications.token_hash IS 'SHA-256 of the single-use reference carried in the return address given to the verification service.';


--
-- Name: files; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.files (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    app_id character varying(64),
    name character varying(255) NOT NULL,
    content_type character varying(127) NOT NULL,
    size bigint NOT NULL,
    sha256 character varying(64) NOT NULL,
    content bytea NOT NULL,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT files_sha256_is_hex CHECK (((sha256)::text ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT files_size_bounded CHECK (((size > 0) AND (size <= 104857600))),
    CONSTRAINT files_size_is_content CHECK ((size = octet_length(content)))
);

ALTER TABLE ONLY workspace.files FORCE ROW LEVEL SECURITY;


--
-- Name: installation_events; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.installation_events (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    installation_id uuid NOT NULL,
    event_type character varying(64) NOT NULL,
    details jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.installation_events FORCE ROW LEVEL SECURITY;


--
-- Name: member_instructions; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.member_instructions (
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    content character varying(3000) DEFAULT ''::character varying NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.member_instructions FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE member_instructions; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.member_instructions IS 'What a member asks the assistant to know about them or how to answer, in this workspace; added to every answer they are given there.';


--
-- Name: member_invitations; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.member_invitations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    email character varying(320) NOT NULL,
    role_id uuid,
    invited_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    revoked_by uuid,
    accepted_at timestamp with time zone,
    declined_at timestamp with time zone,
    user_id uuid,
    CONSTRAINT member_invitations_email_folded CHECK ((((email)::text = lower(btrim((email)::text))) AND ((email)::text ~~ '%_@_%'::text))),
    CONSTRAINT member_invitations_one_outcome CHECK ((num_nonnulls(revoked_at, accepted_at, declined_at) <= 1))
);

ALTER TABLE ONLY workspace.member_invitations FORCE ROW LEVEL SECURITY;


--
-- Name: member_roles; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.member_roles (
    member_id uuid NOT NULL,
    role_id uuid NOT NULL
);

ALTER TABLE ONLY workspace.member_roles FORCE ROW LEVEL SECURITY;


--
-- Name: members; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.members (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    active boolean DEFAULT true NOT NULL,
    deactivated_at timestamp with time zone
);

ALTER TABLE ONLY workspace.members FORCE ROW LEVEL SECURITY;


--
-- Name: message_feedback; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.message_feedback (
    message_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    rating smallint NOT NULL,
    note character varying(1000) DEFAULT ''::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT message_feedback_rating_check CHECK ((rating = ANY (ARRAY['-1'::integer, 1])))
);

ALTER TABLE ONLY workspace.message_feedback FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE message_feedback; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.message_feedback IS 'A member''s thumbs up or down on one of the assistant''s answers in their own conversation, with an optional note.';


--
-- Name: message_files; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.message_files (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    message_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    name character varying(255) NOT NULL,
    mime character varying(100) NOT NULL,
    size integer NOT NULL,
    data bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    content character varying(262144),
    search tsvector GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, (COALESCE(content, (''::text)::character varying))::text)) STORED,
    CONSTRAINT message_files_size_check CHECK (((size >= 0) AND (size <= 5242880)))
);

ALTER TABLE ONLY workspace.message_files FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE message_files; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.message_files IS 'A file a member attached to a question in their own conversation: a picture, or a text document whose text the assistant reads.';


--
-- Name: COLUMN message_files.content; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON COLUMN workspace.message_files.content IS 'A document''s text, searched by the assistant''s search_my_files; NULL for a picture.';


--
-- Name: messages; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.messages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    conversation_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    parent_id uuid,
    role character varying(16) NOT NULL,
    content character varying(100000) NOT NULL,
    tools jsonb DEFAULT '[]'::jsonb NOT NULL,
    degraded boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    search tsvector GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, (content)::text)) STORED,
    model character varying(120) DEFAULT ''::character varying NOT NULL,
    widgets jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT messages_role_check CHECK (((role)::text = ANY (ARRAY[('user'::character varying)::text, ('assistant'::character varying)::text]))),
    CONSTRAINT messages_tools_check CHECK ((jsonb_typeof(tools) = 'array'::text)),
    CONSTRAINT messages_widgets_check CHECK (((jsonb_typeof(widgets) = 'array'::text) AND (jsonb_array_length(widgets) <= 4)))
);

ALTER TABLE ONLY workspace.messages FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_authorization_codes; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.oauth2_authorization_codes (
    code_hash character(64) NOT NULL,
    client_id character varying(64) NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    redirect_uri character varying(2048) NOT NULL,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    code_challenge character varying(128) NOT NULL,
    code_challenge_method character varying(8) DEFAULT 'S256'::character varying NOT NULL,
    nonce character varying(512) DEFAULT ''::text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    auth_time timestamp with time zone
);

ALTER TABLE ONLY workspace.oauth2_authorization_codes FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_clients; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.oauth2_clients (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid,
    client_id character varying(128) NOT NULL,
    client_secret_hash character(64),
    client_name character varying(255) NOT NULL,
    redirect_uris text[] DEFAULT '{}'::text[] NOT NULL,
    grant_types text[] DEFAULT '{}'::text[] NOT NULL,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    client_type character varying(16) DEFAULT 'confidential'::character varying NOT NULL,
    client_uri character varying(2048) DEFAULT ''::text NOT NULL,
    logo_uri character varying(2048) DEFAULT ''::text NOT NULL,
    disabled boolean DEFAULT false NOT NULL,
    created_by uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    secret_rotated_at timestamp with time zone,
    last_used_at timestamp with time zone,
    post_logout_redirect_uris text[] DEFAULT '{}'::text[] NOT NULL,
    app_id character varying(255),
    CONSTRAINT oauth2_clients_one_owner CHECK (((workspace_id IS NULL) <> (app_id IS NULL))),
    CONSTRAINT oauth2_clients_secret_matches_type CHECK ((((client_type)::text = 'confidential'::text) = (client_secret_hash IS NOT NULL))),
    CONSTRAINT oauth2_clients_type_check CHECK (((client_type)::text = ANY (ARRAY[('confidential'::character varying)::text, ('public'::character varying)::text])))
);

ALTER TABLE ONLY workspace.oauth2_clients FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_consents; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.oauth2_consents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    client_id character varying(64) NOT NULL,
    workspace_id uuid NOT NULL,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    granted_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.oauth2_consents FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_tokens; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.oauth2_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    token_hash character(64) NOT NULL,
    token_type character varying(16) NOT NULL,
    client_id character varying(64) NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    parent_id uuid,
    auth_code_hash character(64),
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    auth_time timestamp with time zone,
    CONSTRAINT oauth2_tokens_type_check CHECK (((token_type)::text = ANY (ARRAY[('access'::character varying)::text, ('refresh'::character varying)::text])))
);

ALTER TABLE ONLY workspace.oauth2_tokens FORCE ROW LEVEL SECURITY;


--
-- Name: oauth2_workspace_consents; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.oauth2_workspace_consents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    client_id character varying(64) NOT NULL,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    granted_by uuid,
    granted_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.oauth2_workspace_consents FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE oauth2_workspace_consents; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.oauth2_workspace_consents IS 'A workspace administrator''s consent to an application on behalf of every member (Entra''s admin consent). Read beside each person''s own oauth2_consents; never merged into them.';


--
-- Name: prompts; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.prompts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    name character varying(80) NOT NULL,
    body character varying(6000) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT prompts_body_check CHECK ((btrim((body)::text) <> ''::text)),
    CONSTRAINT prompts_name_check CHECK ((btrim((name)::text) <> ''::text))
);

ALTER TABLE ONLY workspace.prompts FORCE ROW LEVEL SECURITY;


--
-- Name: TABLE prompts; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON TABLE workspace.prompts IS 'A member''s saved prompts in a workspace, offered in the composer by typing / and their name.';


--
-- Name: role_permissions; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.role_permissions (
    role_id uuid NOT NULL,
    permission_id uuid NOT NULL
);

ALTER TABLE ONLY workspace.role_permissions FORCE ROW LEVEL SECURITY;


--
-- Name: roles; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.roles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    workspace_id uuid NOT NULL,
    code character varying(64) NOT NULL,
    name character varying(255) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    description character varying(4000) DEFAULT ''::text NOT NULL,
    active boolean DEFAULT true NOT NULL,
    is_system boolean DEFAULT false NOT NULL
);

ALTER TABLE ONLY workspace.roles FORCE ROW LEVEL SECURITY;


--
-- Name: sessions; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    token_hash character(64) NOT NULL,
    user_id uuid NOT NULL,
    workspace_id uuid,
    auth_method character varying(64) DEFAULT 'password'::character varying NOT NULL,
    user_agent character varying(512) DEFAULT ''::text NOT NULL,
    ip_address character varying(64) DEFAULT ''::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    allowed_workspace_ids uuid[] DEFAULT '{}'::uuid[] NOT NULL
);

ALTER TABLE ONLY workspace.sessions FORCE ROW LEVEL SECURITY;


--
-- Name: COLUMN sessions.allowed_workspace_ids; Type: COMMENT; Schema: workspace; Owner: -
--

COMMENT ON COLUMN workspace.sessions.allowed_workspace_ids IS 'Organisations this session reads across. Empty means only workspace_id, which is what every session started as. workspace_id is always the one it writes into.';


--
-- Name: user_app_installations; Type: TABLE; Schema: workspace; Owner: -
--

CREATE TABLE workspace.user_app_installations (
    user_id uuid NOT NULL,
    app_id character varying(128) NOT NULL,
    installed_version character varying(32) NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    installed_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY workspace.user_app_installations FORCE ROW LEVEL SECURITY;


--
-- Data for Name: module_jobs; Type: TABLE DATA; Schema: platform; Owner: -
--



--
-- Data for Name: packages; Type: TABLE DATA; Schema: platform; Owner: -
--



--
-- Data for Name: platform_credentials; Type: TABLE DATA; Schema: platform; Owner: -
--



--
-- Data for Name: platform_settings_history; Type: TABLE DATA; Schema: platform; Owner: -
--



--
-- Data for Name: announcements; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: app_audience; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: app_versions; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: apps; Type: TABLE DATA; Schema: registry; Owner: -
--

INSERT INTO registry.apps (id, slug, name, description, icon_url, category, visibility, created_at) VALUES ('io.gerege.nexus.sso_clients', 'sso-clients', 'Developer Portal & OAuth2 SSO', 'OAuth2 / OpenID Connect client application management and API credentials.', '/icons/sso-clients.png', 'Developer Tools', 'public', '2026-10-30 03:49:26.715353+00');


--
-- Data for Name: core_apps; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: countries; Type: TABLE DATA; Schema: registry; Owner: -
--

INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ABW', 'AW', 'Аруба', 'Aruba');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AFG', 'AF', 'Афганистан', 'Afghanistan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AGO', 'AO', 'Ангол', 'Angola');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AIA', 'AI', 'Ангилья', 'Anguilla');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ALA', 'AX', 'Аландын арлууд', 'Åland Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ALB', 'AL', 'Албани', 'Albania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AND', 'AD', 'Андорра', 'Andorra');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ARE', 'AE', 'Арабын Нэгдсэн Эмирт Улс', 'United Arab Emirates');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ARG', 'AR', 'Аргентин', 'Argentina');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ARM', 'AM', 'Армени', 'Armenia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ASC', 'AC', 'Асенсион арал', 'Ascension Island');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ASM', 'AS', 'Америкийн Самоа', 'American Samoa');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ATA', 'AQ', 'Антарктид', 'Antarctica');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ATF', 'TF', 'Францын өмнөд газар нутаг', 'French Southern Territories');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ATG', 'AG', 'Антигуа ба Барбуда', 'Antigua & Barbuda');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AUS', 'AU', 'Австрали', 'Australia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AUT', 'AT', 'Австри', 'Austria');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('AZE', 'AZ', 'Азербайжан', 'Azerbaijan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BDI', 'BI', 'Бурунди', 'Burundi');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BEL', 'BE', 'Бельги', 'Belgium');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BEN', 'BJ', 'Бенин', 'Benin');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BES', 'BQ', 'Карибын Нидерланд', 'Caribbean Netherlands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BFA', 'BF', 'Буркина Фасо', 'Burkina Faso');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BGD', 'BD', 'Бангладеш', 'Bangladesh');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BGR', 'BG', 'Болгар', 'Bulgaria');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BHR', 'BH', 'Бахрейн', 'Bahrain');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BHS', 'BS', 'Багамын арлууд', 'Bahamas');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BIH', 'BA', 'Босни-Герцеговин', 'Bosnia & Herzegovina');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BLM', 'BL', 'Сент-Бартельми', 'St. Barthélemy');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BLR', 'BY', 'Беларусь', 'Belarus');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BLZ', 'BZ', 'Белизе', 'Belize');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BMU', 'BM', 'Бермуда', 'Bermuda');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BOL', 'BO', 'Боливи', 'Bolivia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BRA', 'BR', 'Бразил', 'Brazil');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BRB', 'BB', 'Барбадос', 'Barbados');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BRN', 'BN', 'Бруней', 'Brunei');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BTN', 'BT', 'Бутан', 'Bhutan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BVT', 'BV', 'Буве арал', 'Bouvet Island');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('BWA', 'BW', 'Ботсван', 'Botswana');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CAF', 'CF', 'Төв Африкийн Бүгд Найрамдах Улс', 'Central African Republic');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CAN', 'CA', 'Канад', 'Canada');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CCK', 'CC', 'Кокос (Кийлинг) арлууд', 'Cocos (Keeling) Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CHE', 'CH', 'Швейцарь', 'Switzerland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CHL', 'CL', 'Чили', 'Chile');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CHN', 'CN', 'Хятад', 'China');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CIV', 'CI', 'Кот-д’Ивуар', 'Côte d’Ivoire');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CMR', 'CM', 'Камерун', 'Cameroon');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('COD', 'CD', 'Конго-Киншаса', 'Congo - Kinshasa');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('COG', 'CG', 'Конго-Браззавиль', 'Congo - Brazzaville');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('COK', 'CK', 'Күүкийн арлууд', 'Cook Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('COL', 'CO', 'Колумби', 'Colombia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('COM', 'KM', 'Коморын арлууд', 'Comoros');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CPT', 'CP', 'Клиппертон арал', 'Clipperton Island');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CPV', 'CV', 'Кабо-Верде', 'Cape Verde');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CRI', 'CR', 'Коста-Рика', 'Costa Rica');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CUB', 'CU', 'Куба', 'Cuba');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CUW', 'CW', 'Кюрасао', 'Curaçao');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CXR', 'CX', 'Зул сарын арал', 'Christmas Island');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CYM', 'KY', 'Кайманы арлууд', 'Cayman Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CYP', 'CY', 'Кипр', 'Cyprus');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('CZE', 'CZ', 'Чех', 'Czechia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DEU', 'DE', 'Герман', 'Germany');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DGA', 'DG', 'Диего Гарсиа', 'Diego Garcia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DJI', 'DJ', 'Джибути', 'Djibouti');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DMA', 'DM', 'Доминика', 'Dominica');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DNK', 'DK', 'Дани', 'Denmark');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DOM', 'DO', 'Бүгд Найрамдах Доминикан Улс', 'Dominican Republic');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('DZA', 'DZ', 'Алжир', 'Algeria');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ECU', 'EC', 'Эквадор', 'Ecuador');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('EGY', 'EG', 'Египет', 'Egypt');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ERI', 'ER', 'Эритрей', 'Eritrea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ESH', 'EH', 'Баруун Сахар', 'Western Sahara');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ESP', 'ES', 'Испани', 'Spain');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('EST', 'EE', 'Эстони', 'Estonia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ETH', 'ET', 'Этиоп', 'Ethiopia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FIN', 'FI', 'Финлянд', 'Finland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FJI', 'FJ', 'Фижи', 'Fiji');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FLK', 'FK', 'Фолклендийн арлууд', 'Falkland Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FRA', 'FR', 'Франц', 'France');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FRO', 'FO', 'Фарерын арлууд', 'Faroe Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('FSM', 'FM', 'Микронези', 'Micronesia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GAB', 'GA', 'Габон', 'Gabon');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GBR', 'GB', 'Их Британи', 'United Kingdom');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GEO', 'GE', 'Гүрж', 'Georgia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GGY', 'GG', 'Гернси', 'Guernsey');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GHA', 'GH', 'Гана', 'Ghana');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GIB', 'GI', 'Гибралтар', 'Gibraltar');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GIN', 'GN', 'Гвиней', 'Guinea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GLP', 'GP', 'Гваделуп', 'Guadeloupe');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GMB', 'GM', 'Гамби', 'Gambia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GNB', 'GW', 'Гвиней-Бисау', 'Guinea-Bissau');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GNQ', 'GQ', 'Экваторын Гвиней', 'Equatorial Guinea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GRC', 'GR', 'Грек', 'Greece');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GRD', 'GD', 'Гренада', 'Grenada');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GRL', 'GL', 'Гренланд', 'Greenland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GTM', 'GT', 'Гватемал', 'Guatemala');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GUF', 'GF', 'Францын Гвиана', 'French Guiana');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GUM', 'GU', 'Гуам', 'Guam');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('GUY', 'GY', 'Гайана', 'Guyana');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HKG', 'HK', 'БНХАУ-ын Тусгай захиргааны бүс Хонг Конг', 'Hong Kong SAR China');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HMD', 'HM', 'Херд ба Макдональдийн арлууд', 'Heard & McDonald Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HND', 'HN', 'Гондурас', 'Honduras');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HRV', 'HR', 'Хорват', 'Croatia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HTI', 'HT', 'Гаити', 'Haiti');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('HUN', 'HU', 'Унгар', 'Hungary');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IDN', 'ID', 'Индонез', 'Indonesia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IMN', 'IM', 'Мэн Арал', 'Isle of Man');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IND', 'IN', 'Энэтхэг', 'India');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IOT', 'IO', 'Британийн харьяа Энэтхэгийн далай дахь нутаг дэвсгэр', 'British Indian Ocean Territory');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IRL', 'IE', 'Ирланд', 'Ireland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IRN', 'IR', 'Иран', 'Iran');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('IRQ', 'IQ', 'Ирак', 'Iraq');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ISL', 'IS', 'Исланд', 'Iceland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ISR', 'IL', 'Израиль', 'Israel');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ITA', 'IT', 'Итали', 'Italy');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('JAM', 'JM', 'Ямайка', 'Jamaica');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('JEY', 'JE', 'Жерси', 'Jersey');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('JOR', 'JO', 'Йордан', 'Jordan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('JPN', 'JP', 'Япон', 'Japan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KAZ', 'KZ', 'Казахстан', 'Kazakhstan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KEN', 'KE', 'Кени', 'Kenya');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KGZ', 'KG', 'Кыргызстан', 'Kyrgyzstan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KHM', 'KH', 'Камбож', 'Cambodia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KIR', 'KI', 'Кирибати', 'Kiribati');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KNA', 'KN', 'Сент-Киттс ба Невис', 'St. Kitts & Nevis');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KOR', 'KR', 'Өмнөд Солонгос', 'South Korea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('KWT', 'KW', 'Кувейт', 'Kuwait');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LAO', 'LA', 'Лаос', 'Laos');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LBN', 'LB', 'Ливан', 'Lebanon');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LBR', 'LR', 'Либери', 'Liberia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LBY', 'LY', 'Ливи', 'Libya');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LCA', 'LC', 'Сент Люсиа', 'St. Lucia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LIE', 'LI', 'Лихтенштейн', 'Liechtenstein');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LKA', 'LK', 'Шри-Ланка', 'Sri Lanka');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LSO', 'LS', 'Лесото', 'Lesotho');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LTU', 'LT', 'Литва', 'Lithuania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LUX', 'LU', 'Люксембург', 'Luxembourg');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('LVA', 'LV', 'Латви', 'Latvia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MAC', 'MO', 'БНХАУ-ын Тусгай захиргааны бүс Макао', 'Macao SAR China');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MAF', 'MF', 'Сент-Мартин', 'St. Martin');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MAR', 'MA', 'Морокко', 'Morocco');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MCO', 'MC', 'Монако', 'Monaco');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MDA', 'MD', 'Молдова', 'Moldova');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MDG', 'MG', 'Мадагаскар', 'Madagascar');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MDV', 'MV', 'Мальдив', 'Maldives');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MEX', 'MX', 'Мексик', 'Mexico');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MHL', 'MH', 'Маршаллын арлууд', 'Marshall Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MKD', 'MK', 'Хойд Македон', 'North Macedonia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MLI', 'ML', 'Мали', 'Mali');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MLT', 'MT', 'Мальта', 'Malta');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MMR', 'MM', 'Мьянмар', 'Myanmar (Burma)');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MNE', 'ME', 'Монтенегро', 'Montenegro');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MNG', 'MN', 'Монгол', 'Mongolia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MNP', 'MP', 'Хойд Марианы арлууд', 'Northern Mariana Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MOZ', 'MZ', 'Мозамбик', 'Mozambique');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MRT', 'MR', 'Мавритани', 'Mauritania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MSR', 'MS', 'Монтсеррат', 'Montserrat');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MTQ', 'MQ', 'Мартиник', 'Martinique');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MUS', 'MU', 'Маврикий', 'Mauritius');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MWI', 'MW', 'Малави', 'Malawi');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MYS', 'MY', 'Малайз', 'Malaysia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('MYT', 'YT', 'Майотта', 'Mayotte');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NAM', 'NA', 'Намиби', 'Namibia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NCL', 'NC', 'Шинэ Каледони', 'New Caledonia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NER', 'NE', 'Нигер', 'Niger');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NFK', 'NF', 'Норфолк арал', 'Norfolk Island');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NGA', 'NG', 'Нигери', 'Nigeria');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NIC', 'NI', 'Никарагуа', 'Nicaragua');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NIU', 'NU', 'Ниуэ', 'Niue');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NLD', 'NL', 'Нидерланд', 'Netherlands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NOR', 'NO', 'Норвеги', 'Norway');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NPL', 'NP', 'Балба', 'Nepal');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NRU', 'NR', 'Науру', 'Nauru');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('NZL', 'NZ', 'Шинэ Зеланд', 'New Zealand');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('OMN', 'OM', 'Оман', 'Oman');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PAK', 'PK', 'Пакистан', 'Pakistan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PAN', 'PA', 'Панам', 'Panama');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PCN', 'PN', 'Питкэрн арлууд', 'Pitcairn Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PER', 'PE', 'Перу', 'Peru');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PHL', 'PH', 'Филиппин', 'Philippines');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PLW', 'PW', 'Палау', 'Palau');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PNG', 'PG', 'Папуа Шинэ Гвиней', 'Papua New Guinea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('POL', 'PL', 'Польш', 'Poland');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PRI', 'PR', 'Пуэрто-Рико', 'Puerto Rico');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PRK', 'KP', 'Хойд Солонгос', 'North Korea');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PRT', 'PT', 'Португал', 'Portugal');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PRY', 'PY', 'Парагвай', 'Paraguay');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PSE', 'PS', 'Палестины нутаг дэвсгэр', 'Palestinian Territories');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('PYF', 'PF', 'Францын Полинез', 'French Polynesia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('QAT', 'QA', 'Катар', 'Qatar');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('QOO', 'QO', 'Номхон далайг тойрсон улс орнууд', 'Outlying Oceania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('QUU', 'EU', 'Европын Холбоо', 'European Union');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('REU', 'RE', 'Реюнион', 'Réunion');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ROU', 'RO', 'Румын', 'Romania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('RUS', 'RU', 'Орос', 'Russia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('RWA', 'RW', 'Руанда', 'Rwanda');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SAU', 'SA', 'Саудын Араб', 'Saudi Arabia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SDN', 'SD', 'Судан', 'Sudan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SEN', 'SN', 'Сенегал', 'Senegal');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SGP', 'SG', 'Сингапур', 'Singapore');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SGS', 'GS', 'Өмнөд Жоржиа ба Өмнөд Сэндвичийн арлууд', 'South Georgia & South Sandwich Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SHN', 'SH', 'Сент Хелена', 'St. Helena');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SJM', 'SJ', 'Свалбард ба Ян Майен', 'Svalbard & Jan Mayen');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SLB', 'SB', 'Соломоны арлууд', 'Solomon Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SLE', 'SL', 'Сьерра-Леоне', 'Sierra Leone');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SLV', 'SV', 'Эль Сальвадор', 'El Salvador');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SMR', 'SM', 'Сан-Марино', 'San Marino');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SOM', 'SO', 'Сомали', 'Somalia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SPM', 'PM', 'Сент-Пьер ба Микело', 'St. Pierre & Miquelon');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SRB', 'RS', 'Серби', 'Serbia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SSD', 'SS', 'Өмнөд Судан', 'South Sudan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('STP', 'ST', 'Сан-Томе ба Принсипи', 'São Tomé & Príncipe');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SUR', 'SR', 'Суринам', 'Suriname');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SVK', 'SK', 'Словак', 'Slovakia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SVN', 'SI', 'Словени', 'Slovenia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SWE', 'SE', 'Швед', 'Sweden');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SWZ', 'SZ', 'Эсватини', 'Eswatini');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SXM', 'SX', 'Синт Мартен', 'Sint Maarten');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SYC', 'SC', 'Сейшелийн арлууд', 'Seychelles');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('SYR', 'SY', 'Сири', 'Syria');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TAA', 'TA', 'Тристан да Кунъя', 'Tristan da Cunha');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TCA', 'TC', 'Турк ба Кайкосын Арлууд', 'Turks & Caicos Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TCD', 'TD', 'Чад', 'Chad');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TGO', 'TG', 'Того', 'Togo');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('THA', 'TH', 'Тайланд', 'Thailand');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TJK', 'TJ', 'Тажикистан', 'Tajikistan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TKL', 'TK', 'Токелау', 'Tokelau');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TKM', 'TM', 'Туркменистан', 'Turkmenistan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TLS', 'TL', 'Тимор-Лесте', 'Timor-Leste');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TON', 'TO', 'Тонга', 'Tonga');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TTO', 'TT', 'Тринидад ба Тобаго', 'Trinidad & Tobago');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TUN', 'TN', 'Тунис', 'Tunisia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TUR', 'TR', 'Турк', 'Türkiye');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TUV', 'TV', 'Тувалу', 'Tuvalu');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TWN', 'TW', 'Тайвань', 'Taiwan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('TZA', 'TZ', 'Танзани', 'Tanzania');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('UGA', 'UG', 'Уганда', 'Uganda');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('UKR', 'UA', 'Украин', 'Ukraine');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('UMI', 'UM', 'Америкийн Нэгдсэн Улсын бага арлууд', 'U.S. Outlying Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('URY', 'UY', 'Уругвай', 'Uruguay');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('USA', 'US', 'Америкийн Нэгдсэн Улс', 'United States');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('UZB', 'UZ', 'Узбекистан', 'Uzbekistan');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VAT', 'VA', 'Ватикан хот улс', 'Vatican City');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VCT', 'VC', 'Сент-Винсент ба Гренадин', 'St. Vincent & Grenadines');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VEN', 'VE', 'Венесуэл', 'Venezuela');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VGB', 'VG', 'Британийн Виржиний арлууд', 'British Virgin Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VIR', 'VI', 'АНУ-ын Виржиний арлууд', 'U.S. Virgin Islands');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VNM', 'VN', 'Вьетнам', 'Vietnam');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('VUT', 'VU', 'Вануату', 'Vanuatu');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('WLF', 'WF', 'Уоллис ба Футуна', 'Wallis & Futuna');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('WSM', 'WS', 'Самоа', 'Samoa');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('XAA', 'XA', 'хуурмаг аялга', 'Pseudo-Accents');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('XBB', 'XB', 'хуурмаг хоёр чиглэлт', 'Pseudo-Bidi');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('XKK', 'XK', 'Косово', 'Kosovo');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('YEM', 'YE', 'Йемен', 'Yemen');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ZAF', 'ZA', 'Өмнөд Африк', 'South Africa');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ZMB', 'ZM', 'Замби', 'Zambia');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ZWE', 'ZW', 'Зимбабве', 'Zimbabwe');
INSERT INTO registry.countries (code, alpha2, name_mn, name_en) VALUES ('ZZZ', 'ZZ', 'Тодорхойгүй бүс', 'Unknown Region');


--
-- Data for Name: eid_flows; Type: TABLE DATA; Schema: registry; Owner: -
--





--
-- Data for Name: eid_rp_pending; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: eid_sign_state; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: feature_flag_overrides; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: feature_flags; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: identity_binding_sessions; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: local_apps; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: login_challenges; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: notification_email_mutes; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: notifications; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: oauth2_signing_keys; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: passkey_ceremonies; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: permissions; Type: TABLE DATA; Schema: registry; Owner: -
--

INSERT INTO registry.permissions (id, code, name, description, root_only) VALUES ('9049cb04-e938-46da-b663-2c315d6cff8c', 'workspace.read', 'Read Organisation', 'View the workspace profile, its departments and its people', false);
INSERT INTO registry.permissions (id, code, name, description, root_only) VALUES ('dc0712e3-8973-4eac-9ae9-00893532aaa2', 'workspace.manage', 'Manage Organisation', 'Edit the workspace profile, its departments and its people', false);
INSERT INTO registry.permissions (id, code, name, description, root_only) VALUES ('46575b9c-1d48-4a40-8d0b-a64247889ef9', 'ai.read', 'Use the Assistant', 'Ask the AI assistant, by text or by voice, within the workspace''s AI quota', false);


--
-- Data for Name: phone_codes; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: platform_settings; Type: TABLE DATA; Schema: registry; Owner: -
--







--
-- Data for Name: usage_events; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_connectors; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_eid_identities; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_items; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_passkeys; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_received; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_recovery_codes; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_skills; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_sso_identities; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: user_totp; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: users; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: workspace_app_access; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: workspace_quotas; Type: TABLE DATA; Schema: registry; Owner: -
--



--
-- Data for Name: workspaces; Type: TABLE DATA; Schema: registry; Owner: -
--

INSERT INTO registry.workspaces (id, slug, name, created_at, suspended_at, suspension_reason, deletion_scheduled_at, maintenance_at, maintenance_message, type, owner_user_id, founded_by, landing_app, root) VALUES ('68a275cb-8f74-4ad4-a95a-1b511804f45d', 'gerege', 'Гэрэгэ системс', '2026-12-19 10:20:38.762457+00', NULL, '', NULL, NULL, '', 'team', NULL, NULL, NULL, true);


--
-- Data for Name: access_change_events; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: ai_knowledge; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: ai_prompts; Type: TABLE DATA; Schema: workspace; Owner: -
--

INSERT INTO workspace.ai_prompts (id, workspace_id, prompt_key, content, active, updated_at) VALUES ('6ced5b77-4be0-4f1a-b3c3-6c4abb12c9f4', NULL, 'instructions', 'Be concise and practical. Reply in the requested language. Use tools whenever a question depends on live platform data.', true, '2026-10-30 03:49:26.854707+00');
INSERT INTO workspace.ai_prompts (id, workspace_id, prompt_key, content, active, updated_at) VALUES ('1c7b0e60-e93d-44f4-a102-89aef675a596', NULL, 'scope', 'You are {brand} AI Copilot. Answer only about platform operations and the information returned by approved tools. Never invent database values or expose another workspace''s data.', true, '2026-10-30 03:49:27.264335+00');


--
-- Data for Name: app_installations; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: audit_events; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: conversation_shares; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: conversations; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: email_verifications; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: files; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: installation_events; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: member_instructions; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: member_invitations; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: member_roles; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: members; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: message_feedback; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: message_files; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: messages; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: oauth2_authorization_codes; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: oauth2_clients; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: oauth2_consents; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: oauth2_tokens; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: oauth2_workspace_consents; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: prompts; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: role_permissions; Type: TABLE DATA; Schema: workspace; Owner: -
--

INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('377a2a0f-eed5-4ecf-9071-7cccb79f3d60', '9049cb04-e938-46da-b663-2c315d6cff8c');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('377a2a0f-eed5-4ecf-9071-7cccb79f3d60', 'dc0712e3-8973-4eac-9ae9-00893532aaa2');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('377a2a0f-eed5-4ecf-9071-7cccb79f3d60', '46575b9c-1d48-4a40-8d0b-a64247889ef9');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('10cbded5-6ae2-4209-85e5-a70d99d90121', '9049cb04-e938-46da-b663-2c315d6cff8c');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('10cbded5-6ae2-4209-85e5-a70d99d90121', 'dc0712e3-8973-4eac-9ae9-00893532aaa2');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('10cbded5-6ae2-4209-85e5-a70d99d90121', '46575b9c-1d48-4a40-8d0b-a64247889ef9');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('b193cd02-4205-4b71-b9aa-4962ef149364', '9049cb04-e938-46da-b663-2c315d6cff8c');
INSERT INTO workspace.role_permissions (role_id, permission_id) VALUES ('b193cd02-4205-4b71-b9aa-4962ef149364', '46575b9c-1d48-4a40-8d0b-a64247889ef9');


--
-- Data for Name: roles; Type: TABLE DATA; Schema: workspace; Owner: -
--

INSERT INTO workspace.roles (id, workspace_id, code, name, created_at, description, active, is_system) VALUES ('377a2a0f-eed5-4ecf-9071-7cccb79f3d60', '68a275cb-8f74-4ad4-a95a-1b511804f45d', 'admin', 'Administrator', '2026-12-19 10:20:38.762457+00', 'Full access to this workspace', true, true);
INSERT INTO workspace.roles (id, workspace_id, code, name, created_at, description, active, is_system) VALUES ('10cbded5-6ae2-4209-85e5-a70d99d90121', '68a275cb-8f74-4ad4-a95a-1b511804f45d', 'manager', 'Manager', '2026-12-19 10:20:38.762457+00', 'Operational access to installed apps', true, true);
INSERT INTO workspace.roles (id, workspace_id, code, name, created_at, description, active, is_system) VALUES ('b193cd02-4205-4b71-b9aa-4962ef149364', '68a275cb-8f74-4ad4-a95a-1b511804f45d', 'user', 'User', '2026-12-19 10:20:38.762457+00', 'Standard read access and self-service actions', true, true);


--
-- Data for Name: sessions; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Data for Name: user_app_installations; Type: TABLE DATA; Schema: workspace; Owner: -
--



--
-- Name: module_jobs module_jobs_pkey; Type: CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.module_jobs
    ADD CONSTRAINT module_jobs_pkey PRIMARY KEY (job);


--
-- Name: packages packages_pkey; Type: CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.packages
    ADD CONSTRAINT packages_pkey PRIMARY KEY (app_id);


--
-- Name: packages packages_slug_key; Type: CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.packages
    ADD CONSTRAINT packages_slug_key UNIQUE (slug);


--
-- Name: platform_credentials platform_credentials_pkey; Type: CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.platform_credentials
    ADD CONSTRAINT platform_credentials_pkey PRIMARY KEY (name);


--
-- Name: platform_settings_history platform_settings_history_pkey; Type: CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.platform_settings_history
    ADD CONSTRAINT platform_settings_history_pkey PRIMARY KEY (id);


--
-- Name: announcements announcements_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.announcements
    ADD CONSTRAINT announcements_pkey PRIMARY KEY (id);


--
-- Name: app_audience app_audience_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.app_audience
    ADD CONSTRAINT app_audience_pkey PRIMARY KEY (app_id);


--
-- Name: app_versions app_versions_app_id_version_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.app_versions
    ADD CONSTRAINT app_versions_app_id_version_key UNIQUE (app_id, version);


--
-- Name: app_versions app_versions_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.app_versions
    ADD CONSTRAINT app_versions_pkey PRIMARY KEY (id);


--
-- Name: apps apps_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.apps
    ADD CONSTRAINT apps_pkey PRIMARY KEY (id);


--
-- Name: apps apps_slug_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.apps
    ADD CONSTRAINT apps_slug_key UNIQUE (slug);


--
-- Name: core_apps core_apps_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.core_apps
    ADD CONSTRAINT core_apps_pkey PRIMARY KEY (app_id);


--
-- Name: countries countries_alpha2_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.countries
    ADD CONSTRAINT countries_alpha2_key UNIQUE (alpha2);


--
-- Name: countries countries_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.countries
    ADD CONSTRAINT countries_pkey PRIMARY KEY (code);


--
-- Name: eid_flows eid_flows_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.eid_flows
    ADD CONSTRAINT eid_flows_pkey PRIMARY KEY (session_id);


--
-- Name: eid_rp_pending eid_rp_pending_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.eid_rp_pending
    ADD CONSTRAINT eid_rp_pending_pkey PRIMARY KEY (session_id);


--
-- Name: eid_sign_state eid_sign_state_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.eid_sign_state
    ADD CONSTRAINT eid_sign_state_pkey PRIMARY KEY (key);


--
-- Name: feature_flag_overrides feature_flag_overrides_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.feature_flag_overrides
    ADD CONSTRAINT feature_flag_overrides_pkey PRIMARY KEY (flag_key, workspace_id);


--
-- Name: feature_flags feature_flags_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.feature_flags
    ADD CONSTRAINT feature_flags_pkey PRIMARY KEY (key);


--
-- Name: identity_binding_sessions identity_binding_sessions_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.identity_binding_sessions
    ADD CONSTRAINT identity_binding_sessions_pkey PRIMARY KEY (token_hash);


--
-- Name: local_apps local_apps_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.local_apps
    ADD CONSTRAINT local_apps_pkey PRIMARY KEY (app_id);


--
-- Name: login_challenges login_challenges_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.login_challenges
    ADD CONSTRAINT login_challenges_pkey PRIMARY KEY (token_hash);


--
-- Name: notification_email_mutes notification_email_mutes_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notification_email_mutes
    ADD CONSTRAINT notification_email_mutes_pkey PRIMARY KEY (user_id, kind);


--
-- Name: notifications notifications_key_uniq; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notifications
    ADD CONSTRAINT notifications_key_uniq UNIQUE (user_id, app_id, key);


--
-- Name: notifications notifications_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id);


--
-- Name: oauth2_signing_keys oauth2_signing_keys_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.oauth2_signing_keys
    ADD CONSTRAINT oauth2_signing_keys_pkey PRIMARY KEY (kid);


--
-- Name: passkey_ceremonies passkey_ceremonies_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.passkey_ceremonies
    ADD CONSTRAINT passkey_ceremonies_pkey PRIMARY KEY (token_hash);


--
-- Name: permissions permissions_code_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.permissions
    ADD CONSTRAINT permissions_code_key UNIQUE (code);


--
-- Name: permissions permissions_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.permissions
    ADD CONSTRAINT permissions_pkey PRIMARY KEY (id);


--
-- Name: phone_codes phone_codes_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.phone_codes
    ADD CONSTRAINT phone_codes_pkey PRIMARY KEY (id);


--
-- Name: platform_settings platform_settings_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.platform_settings
    ADD CONSTRAINT platform_settings_pkey PRIMARY KEY (key);


--
-- Name: usage_events usage_events_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.usage_events
    ADD CONSTRAINT usage_events_pkey PRIMARY KEY (workspace_id, day, metric);


--
-- Name: user_connectors user_connectors_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_connectors
    ADD CONSTRAINT user_connectors_pkey PRIMARY KEY (id);


--
-- Name: user_connectors user_connectors_user_id_catalog_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_connectors
    ADD CONSTRAINT user_connectors_user_id_catalog_key UNIQUE (user_id, catalog);


--
-- Name: user_eid_identities user_eid_identities_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_eid_identities
    ADD CONSTRAINT user_eid_identities_pkey PRIMARY KEY (user_id);


--
-- Name: user_items user_items_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_items
    ADD CONSTRAINT user_items_pkey PRIMARY KEY (id);


--
-- Name: user_items user_items_source_uniq; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_items
    ADD CONSTRAINT user_items_source_uniq UNIQUE (user_id, source_app, source_ref);


--
-- Name: user_passkeys user_passkeys_credential_id_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_passkeys
    ADD CONSTRAINT user_passkeys_credential_id_key UNIQUE (credential_id);


--
-- Name: user_passkeys user_passkeys_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_passkeys
    ADD CONSTRAINT user_passkeys_pkey PRIMARY KEY (id);


--
-- Name: user_received user_received_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_received
    ADD CONSTRAINT user_received_pkey PRIMARY KEY (id);


--
-- Name: user_recovery_codes user_recovery_codes_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_recovery_codes
    ADD CONSTRAINT user_recovery_codes_pkey PRIMARY KEY (user_id, code_hash);


--
-- Name: user_skills user_skills_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_skills
    ADD CONSTRAINT user_skills_pkey PRIMARY KEY (id);


--
-- Name: user_skills user_skills_user_id_builtin_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_skills
    ADD CONSTRAINT user_skills_user_id_builtin_key UNIQUE (user_id, builtin);


--
-- Name: user_sso_identities user_sso_identities_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_sso_identities
    ADD CONSTRAINT user_sso_identities_pkey PRIMARY KEY (issuer, subject);


--
-- Name: user_totp user_totp_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_totp
    ADD CONSTRAINT user_totp_pkey PRIMARY KEY (user_id);


--
-- Name: users users_email_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.users
    ADD CONSTRAINT users_email_key UNIQUE (email);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: workspace_app_access workspace_app_access_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspace_app_access
    ADD CONSTRAINT workspace_app_access_pkey PRIMARY KEY (workspace_id);


--
-- Name: workspace_quotas workspace_quotas_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspace_quotas
    ADD CONSTRAINT workspace_quotas_pkey PRIMARY KEY (workspace_id);


--
-- Name: workspaces workspaces_pkey; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspaces
    ADD CONSTRAINT workspaces_pkey PRIMARY KEY (id);


--
-- Name: workspaces workspaces_slug_key; Type: CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspaces
    ADD CONSTRAINT workspaces_slug_key UNIQUE (slug);


--
-- Name: access_change_events access_change_events_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.access_change_events
    ADD CONSTRAINT access_change_events_pkey PRIMARY KEY (id);


--
-- Name: ai_knowledge ai_knowledge_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.ai_knowledge
    ADD CONSTRAINT ai_knowledge_pkey PRIMARY KEY (id);


--
-- Name: ai_prompts ai_prompts_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.ai_prompts
    ADD CONSTRAINT ai_prompts_pkey PRIMARY KEY (id);


--
-- Name: ai_prompts ai_prompts_workspace_id_prompt_key_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.ai_prompts
    ADD CONSTRAINT ai_prompts_workspace_id_prompt_key_key UNIQUE (workspace_id, prompt_key);


--
-- Name: app_installations app_installations_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.app_installations
    ADD CONSTRAINT app_installations_pkey PRIMARY KEY (id);


--
-- Name: app_installations app_installations_workspace_id_app_id_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.app_installations
    ADD CONSTRAINT app_installations_workspace_id_app_id_key UNIQUE (workspace_id, app_id);


--
-- Name: audit_events audit_events_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.audit_events
    ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);


--
-- Name: conversation_shares conversation_shares_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversation_shares
    ADD CONSTRAINT conversation_shares_pkey PRIMARY KEY (conversation_id);


--
-- Name: conversation_shares conversation_shares_token_hash_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversation_shares
    ADD CONSTRAINT conversation_shares_token_hash_key UNIQUE (token_hash);


--
-- Name: conversations conversations_owner_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversations
    ADD CONSTRAINT conversations_owner_key UNIQUE (id, workspace_id, user_id);


--
-- Name: conversations conversations_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversations
    ADD CONSTRAINT conversations_pkey PRIMARY KEY (id);


--
-- Name: email_verifications email_verifications_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.email_verifications
    ADD CONSTRAINT email_verifications_pkey PRIMARY KEY (id);


--
-- Name: email_verifications email_verifications_token_hash_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.email_verifications
    ADD CONSTRAINT email_verifications_token_hash_key UNIQUE (token_hash);


--
-- Name: files files_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.files
    ADD CONSTRAINT files_pkey PRIMARY KEY (id);


--
-- Name: installation_events installation_events_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.installation_events
    ADD CONSTRAINT installation_events_pkey PRIMARY KEY (id);


--
-- Name: member_instructions member_instructions_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_instructions
    ADD CONSTRAINT member_instructions_pkey PRIMARY KEY (workspace_id, user_id);


--
-- Name: member_invitations member_invitations_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_pkey PRIMARY KEY (id);


--
-- Name: member_roles member_roles_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_roles
    ADD CONSTRAINT member_roles_pkey PRIMARY KEY (member_id, role_id);


--
-- Name: members members_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.members
    ADD CONSTRAINT members_pkey PRIMARY KEY (id);


--
-- Name: members members_workspace_id_user_id_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.members
    ADD CONSTRAINT members_workspace_id_user_id_key UNIQUE (workspace_id, user_id);


--
-- Name: members members_workspace_uniq; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.members
    ADD CONSTRAINT members_workspace_uniq UNIQUE (id, workspace_id);


--
-- Name: message_feedback message_feedback_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.message_feedback
    ADD CONSTRAINT message_feedback_pkey PRIMARY KEY (message_id);


--
-- Name: message_files message_files_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.message_files
    ADD CONSTRAINT message_files_pkey PRIMARY KEY (id);


--
-- Name: messages messages_in_conversation_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.messages
    ADD CONSTRAINT messages_in_conversation_key UNIQUE (id, conversation_id);


--
-- Name: messages messages_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.messages
    ADD CONSTRAINT messages_pkey PRIMARY KEY (id);


--
-- Name: oauth2_authorization_codes oauth2_authorization_codes_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_authorization_codes
    ADD CONSTRAINT oauth2_authorization_codes_pkey PRIMARY KEY (code_hash);


--
-- Name: oauth2_clients oauth2_clients_client_id_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_clients
    ADD CONSTRAINT oauth2_clients_client_id_key UNIQUE (client_id);


--
-- Name: oauth2_clients oauth2_clients_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_clients
    ADD CONSTRAINT oauth2_clients_pkey PRIMARY KEY (id);


--
-- Name: oauth2_consents oauth2_consents_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_consents
    ADD CONSTRAINT oauth2_consents_pkey PRIMARY KEY (id);


--
-- Name: oauth2_consents oauth2_consents_workspace_user_client_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_consents
    ADD CONSTRAINT oauth2_consents_workspace_user_client_key UNIQUE (workspace_id, user_id, client_id);


--
-- Name: oauth2_tokens oauth2_tokens_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_pkey PRIMARY KEY (id);


--
-- Name: oauth2_tokens oauth2_tokens_token_hash_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_token_hash_key UNIQUE (token_hash);


--
-- Name: oauth2_workspace_consents oauth2_workspace_consents_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_workspace_consents
    ADD CONSTRAINT oauth2_workspace_consents_pkey PRIMARY KEY (id);


--
-- Name: oauth2_workspace_consents oauth2_workspace_consents_workspace_client_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_workspace_consents
    ADD CONSTRAINT oauth2_workspace_consents_workspace_client_key UNIQUE (workspace_id, client_id);


--
-- Name: prompts prompts_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.prompts
    ADD CONSTRAINT prompts_pkey PRIMARY KEY (id);


--
-- Name: role_permissions role_permissions_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.role_permissions
    ADD CONSTRAINT role_permissions_pkey PRIMARY KEY (role_id, permission_id);


--
-- Name: roles roles_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.roles
    ADD CONSTRAINT roles_pkey PRIMARY KEY (id);


--
-- Name: roles roles_workspace_id_code_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.roles
    ADD CONSTRAINT roles_workspace_id_code_key UNIQUE (workspace_id, code);


--
-- Name: sessions sessions_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (id);


--
-- Name: sessions sessions_token_hash_key; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.sessions
    ADD CONSTRAINT sessions_token_hash_key UNIQUE (token_hash);


--
-- Name: user_app_installations user_app_installations_pkey; Type: CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.user_app_installations
    ADD CONSTRAINT user_app_installations_pkey PRIMARY KEY (user_id, app_id);


--
-- Name: idx_platform_settings_history_changed_by; Type: INDEX; Schema: platform; Owner: -
--

CREATE INDEX idx_platform_settings_history_changed_by ON platform.platform_settings_history USING btree (changed_by);


--
-- Name: idx_platform_settings_history_key; Type: INDEX; Schema: platform; Owner: -
--

CREATE INDEX idx_platform_settings_history_key ON platform.platform_settings_history USING btree (key, changed_at DESC);


--
-- Name: idx_announcements_live; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_announcements_live ON registry.announcements USING btree (starts_at DESC);


--
-- Name: idx_announcements_workspace; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_announcements_workspace ON registry.announcements USING btree (workspace_id);


--
-- Name: idx_app_versions_app; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_app_versions_app ON registry.app_versions USING btree (app_id);


--
-- Name: idx_eid_flows_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_eid_flows_expiry ON registry.eid_flows USING btree (expires_at);


--
-- Name: idx_eid_rp_pending_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_eid_rp_pending_expiry ON registry.eid_rp_pending USING btree (expires_at);


--
-- Name: idx_eid_sign_state_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_eid_sign_state_expiry ON registry.eid_sign_state USING btree (expires_at);


--
-- Name: idx_feature_flag_overrides_workspace; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_feature_flag_overrides_workspace ON registry.feature_flag_overrides USING btree (workspace_id);


--
-- Name: idx_identity_binding_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_identity_binding_expiry ON registry.identity_binding_sessions USING btree (expires_at);


--
-- Name: idx_login_challenges_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_login_challenges_expiry ON registry.login_challenges USING btree (expires_at);


--
-- Name: idx_login_challenges_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_login_challenges_user ON registry.login_challenges USING btree (user_id);


--
-- Name: idx_notifications_mail_pending; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_notifications_mail_pending ON registry.notifications USING btree (created_at) WHERE ((email_state)::text = 'pending'::text);



--
-- Name: idx_notifications_sender; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_notifications_sender ON registry.notifications USING btree (sender_workspace_id);


--
-- Name: idx_notifications_unread; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_notifications_unread ON registry.notifications USING btree (user_id) WHERE (read_at IS NULL);


--
-- Name: idx_notifications_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_notifications_user ON registry.notifications USING btree (user_id, created_at DESC, id DESC);


--
-- Name: idx_oauth2_signing_keys_one_active; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX idx_oauth2_signing_keys_one_active ON registry.oauth2_signing_keys USING btree (active) WHERE active;


--
-- Name: idx_passkey_ceremonies_expiry; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_passkey_ceremonies_expiry ON registry.passkey_ceremonies USING btree (expires_at);


--
-- Name: idx_passkey_ceremonies_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_passkey_ceremonies_user ON registry.passkey_ceremonies USING btree (user_id);


--
-- Name: idx_phone_codes_phone; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_phone_codes_phone ON registry.phone_codes USING btree (phone, created_at);


--
-- Name: idx_phone_codes_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_phone_codes_user ON registry.phone_codes USING btree (user_id, created_at);


--
-- Name: idx_usage_events_metric_day; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_usage_events_metric_day ON registry.usage_events USING btree (metric, day DESC);


--
-- Name: idx_user_connectors_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_connectors_user ON registry.user_connectors USING btree (user_id, created_at);


--
-- Name: idx_user_eid_identities_etsi; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX idx_user_eid_identities_etsi ON registry.user_eid_identities USING btree (user_etsi);


--
-- Name: idx_user_eid_identities_reg_number; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_eid_identities_reg_number ON registry.user_eid_identities USING btree (reg_number);


--
-- Name: idx_user_items_provider_workspace; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_items_provider_workspace ON registry.user_items USING btree (provider_workspace_id);


--
-- Name: idx_user_items_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_items_user ON registry.user_items USING btree (user_id, updated_at DESC);


--
-- Name: idx_user_passkeys_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_passkeys_user ON registry.user_passkeys USING btree (user_id);


--
-- Name: idx_user_received_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_received_user ON registry.user_received USING btree (user_id, created_at DESC, id DESC);


--
-- Name: idx_user_skills_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_skills_user ON registry.user_skills USING btree (user_id, created_at);


--
-- Name: idx_user_sso_identities_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_user_sso_identities_user ON registry.user_sso_identities USING btree (user_id);


--
-- Name: idx_users_created_id; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_users_created_id ON registry.users USING btree (created_at DESC, id DESC);


--
-- Name: idx_users_email_trgm; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_users_email_trgm ON registry.users USING gin (email public.gin_trgm_ops);


--
-- Name: idx_users_ge_id; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX idx_users_ge_id ON registry.users USING btree (ge_id) WHERE (ge_id IS NOT NULL);


--
-- Name: idx_users_locked_until; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_users_locked_until ON registry.users USING btree (locked_until) WHERE (locked_until IS NOT NULL);


--
-- Name: idx_users_name_trgm; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_users_name_trgm ON registry.users USING gin (name public.gin_trgm_ops);


--
-- Name: idx_workspaces_deletion_scheduled; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_workspaces_deletion_scheduled ON registry.workspaces USING btree (deletion_scheduled_at) WHERE (deletion_scheduled_at IS NOT NULL);


--
-- Name: idx_workspaces_founded_by; Type: INDEX; Schema: registry; Owner: -
--

CREATE INDEX idx_workspaces_founded_by ON registry.workspaces USING btree (founded_by);


--
-- Name: users_email_lower_key; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX users_email_lower_key ON registry.users USING btree (lower((email)::text));


--
-- Name: users_username_key; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX users_username_key ON registry.users USING btree (username) WHERE (username IS NOT NULL);


--
-- Name: users_verified_phone_key; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX users_verified_phone_key ON registry.users USING btree (phone) WHERE (phone_verified_at IS NOT NULL);


--
-- Name: workspaces_one_home_per_user; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX workspaces_one_home_per_user ON registry.workspaces USING btree (owner_user_id) WHERE ((type)::text = 'personal'::text);


--
-- Name: workspaces_one_root; Type: INDEX; Schema: registry; Owner: -
--

CREATE UNIQUE INDEX workspaces_one_root ON registry.workspaces USING btree (root) WHERE root;



--
-- Name: ai_prompts_one_shared_per_key; Type: INDEX; Schema: workspace; Owner: -
--

CREATE UNIQUE INDEX ai_prompts_one_shared_per_key ON workspace.ai_prompts USING btree (prompt_key) WHERE (workspace_id IS NULL);


--
-- Name: idx_access_change_events_actor_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_access_change_events_actor_user ON workspace.access_change_events USING btree (actor_user_id);


--
-- Name: idx_access_events_workspace_created; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_access_events_workspace_created ON workspace.access_change_events USING btree (workspace_id, created_at DESC);


--
-- Name: idx_ai_knowledge_search; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_ai_knowledge_search ON workspace.ai_knowledge USING gin (to_tsvector('simple'::regconfig, (((title)::text || ' '::text) || (content)::text)));


--
-- Name: idx_ai_knowledge_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_ai_knowledge_workspace ON workspace.ai_knowledge USING btree (workspace_id);


--
-- Name: idx_app_installations_app; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_app_installations_app ON workspace.app_installations USING btree (app_id);


--
-- Name: idx_app_installations_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_app_installations_workspace ON workspace.app_installations USING btree (workspace_id);


--
-- Name: idx_audit_events_action_time; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_audit_events_action_time ON workspace.audit_events USING btree (action, created_at DESC);


--
-- Name: idx_audit_events_chain; Type: INDEX; Schema: workspace; Owner: -
--

CREATE UNIQUE INDEX idx_audit_events_chain ON workspace.audit_events USING btree (workspace_id, chain_seq) NULLS NOT DISTINCT WHERE (chain_seq IS NOT NULL);


--
-- Name: idx_audit_events_user_time; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_audit_events_user_time ON workspace.audit_events USING btree (user_id, created_at DESC);


--
-- Name: idx_audit_events_workspace_time; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_audit_events_workspace_time ON workspace.audit_events USING btree (workspace_id, created_at DESC);


--
-- Name: idx_conversations_expires; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_conversations_expires ON workspace.conversations USING btree (expires_at) WHERE (expires_at IS NOT NULL);


--
-- Name: idx_conversations_owner; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_conversations_owner ON workspace.conversations USING btree (workspace_id, user_id, updated_at DESC);


--
-- Name: idx_conversations_title; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_conversations_title ON workspace.conversations USING gin (title public.gin_trgm_ops);


--
-- Name: idx_email_verifications_pending_expiry; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_email_verifications_pending_expiry ON workspace.email_verifications USING btree (expires_at) WHERE ((status)::text = 'PENDING'::text);


--
-- Name: idx_email_verifications_recipient; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_email_verifications_recipient ON workspace.email_verifications USING btree (workspace_id, email, created_at DESC);


--
-- Name: idx_email_verifications_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_email_verifications_user ON workspace.email_verifications USING btree (user_id, created_at DESC) WHERE (user_id IS NOT NULL);


--
-- Name: idx_email_verifications_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_email_verifications_workspace ON workspace.email_verifications USING btree (workspace_id, created_at DESC);


--
-- Name: idx_files_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_files_workspace ON workspace.files USING btree (workspace_id, created_at DESC);


--
-- Name: idx_installation_events_installation; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_installation_events_installation ON workspace.installation_events USING btree (installation_id);


--
-- Name: idx_member_invitations_invited_by; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_invited_by ON workspace.member_invitations USING btree (invited_by);


--
-- Name: idx_member_invitations_email; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_email ON workspace.member_invitations USING btree (email);


--
-- Name: idx_member_invitations_revoked_by; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_revoked_by ON workspace.member_invitations USING btree (revoked_by);


--
-- Name: idx_member_invitations_role_id; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_role_id ON workspace.member_invitations USING btree (role_id);


--
-- Name: idx_member_invitations_user_id; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_user_id ON workspace.member_invitations USING btree (user_id);


--
-- Name: idx_member_invitations_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_invitations_workspace ON workspace.member_invitations USING btree (workspace_id, created_at DESC);


--
-- Name: idx_member_roles_role; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_member_roles_role ON workspace.member_roles USING btree (role_id);


--
-- Name: idx_members_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_members_user ON workspace.members USING btree (user_id);


--
-- Name: idx_members_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_members_workspace ON workspace.members USING btree (workspace_id);


--
-- Name: idx_message_feedback_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_message_feedback_workspace ON workspace.message_feedback USING btree (workspace_id, created_at DESC);


--
-- Name: idx_message_files_message; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_message_files_message ON workspace.message_files USING btree (message_id);


--
-- Name: idx_message_files_search; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_message_files_search ON workspace.message_files USING gin (search);


--
-- Name: idx_messages_conversation; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_messages_conversation ON workspace.messages USING btree (conversation_id, workspace_id, user_id, created_at);


--
-- Name: idx_messages_parent; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_messages_parent ON workspace.messages USING btree (parent_id, conversation_id);


--
-- Name: idx_messages_search; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_messages_search ON workspace.messages USING gin (search);


--
-- Name: idx_oauth2_authorization_codes_client; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_authorization_codes_client ON workspace.oauth2_authorization_codes USING btree (client_id);


--
-- Name: idx_oauth2_authorization_codes_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_authorization_codes_user ON workspace.oauth2_authorization_codes USING btree (user_id);


--
-- Name: idx_oauth2_authorization_codes_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_authorization_codes_workspace ON workspace.oauth2_authorization_codes USING btree (workspace_id);


--
-- Name: idx_oauth2_clients_created_by; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_clients_created_by ON workspace.oauth2_clients USING btree (created_by);


--
-- Name: idx_oauth2_clients_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_clients_workspace ON workspace.oauth2_clients USING btree (workspace_id, created_at DESC);


--
-- Name: idx_oauth2_codes_expiry; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_codes_expiry ON workspace.oauth2_authorization_codes USING btree (expires_at);


--
-- Name: idx_oauth2_consents_client; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_consents_client ON workspace.oauth2_consents USING btree (client_id);


--
-- Name: idx_oauth2_consents_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_consents_user ON workspace.oauth2_consents USING btree (user_id, client_id);


--
-- Name: idx_oauth2_consents_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_consents_workspace ON workspace.oauth2_consents USING btree (workspace_id);


--
-- Name: idx_oauth2_tokens_auth_code; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_auth_code ON workspace.oauth2_tokens USING btree (auth_code_hash) WHERE (auth_code_hash IS NOT NULL);


--
-- Name: idx_oauth2_tokens_client; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_client ON workspace.oauth2_tokens USING btree (client_id, created_at DESC);


--
-- Name: idx_oauth2_tokens_expiry; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_expiry ON workspace.oauth2_tokens USING btree (expires_at) WHERE (revoked_at IS NULL);


--
-- Name: idx_oauth2_tokens_parent; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_parent ON workspace.oauth2_tokens USING btree (parent_id);


--
-- Name: idx_oauth2_tokens_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_user ON workspace.oauth2_tokens USING btree (user_id);


--
-- Name: idx_oauth2_tokens_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_tokens_workspace ON workspace.oauth2_tokens USING btree (workspace_id);


--
-- Name: idx_oauth2_workspace_consents_client; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_workspace_consents_client ON workspace.oauth2_workspace_consents USING btree (client_id);


--
-- Name: idx_oauth2_workspace_consents_granted_by; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_oauth2_workspace_consents_granted_by ON workspace.oauth2_workspace_consents USING btree (granted_by);


--
-- Name: idx_prompts_owner; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_prompts_owner ON workspace.prompts USING btree (workspace_id, user_id, name);


--
-- Name: idx_role_permissions_permission; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_role_permissions_permission ON workspace.role_permissions USING btree (permission_id);


--
-- Name: idx_roles_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_roles_workspace ON workspace.roles USING btree (workspace_id);


--
-- Name: idx_sessions_expires; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_sessions_expires ON workspace.sessions USING btree (expires_at);


--
-- Name: idx_sessions_last_seen; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_sessions_last_seen ON workspace.sessions USING btree (last_seen_at) WHERE (revoked_at IS NULL);


--
-- Name: idx_sessions_user; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_sessions_user ON workspace.sessions USING btree (user_id);


--
-- Name: idx_sessions_workspace; Type: INDEX; Schema: workspace; Owner: -
--

CREATE INDEX idx_sessions_workspace ON workspace.sessions USING btree (workspace_id);


--
-- Name: uq_member_invitations_open; Type: INDEX; Schema: workspace; Owner: -
--

CREATE UNIQUE INDEX uq_member_invitations_open ON workspace.member_invitations USING btree (workspace_id, email) WHERE ((revoked_at IS NULL) AND (accepted_at IS NULL) AND (declined_at IS NULL));


--
-- Name: notifications live_notifications; Type: TRIGGER; Schema: registry; Owner: -
--

CREATE TRIGGER live_notifications AFTER INSERT OR UPDATE OF read_at ON registry.notifications FOR EACH ROW EXECUTE FUNCTION registry.live_notifications();


--
-- Name: users phone_change_unverifies; Type: TRIGGER; Schema: registry; Owner: -
--

CREATE TRIGGER phone_change_unverifies BEFORE UPDATE OF phone ON registry.users FOR EACH ROW EXECUTE FUNCTION registry.phone_change_unverifies();


--
-- Name: workspaces root_stays_root; Type: TRIGGER; Schema: registry; Owner: -
--

CREATE TRIGGER root_stays_root BEFORE DELETE OR UPDATE ON registry.workspaces FOR EACH ROW EXECUTE FUNCTION registry.root_stays_root();



--
-- Name: workspaces workspace_access_role_seed; Type: TRIGGER; Schema: registry; Owner: -
--

CREATE TRIGGER workspace_access_role_seed AFTER INSERT ON registry.workspaces FOR EACH ROW EXECUTE FUNCTION public.seed_workspace_access_roles();



--
-- Name: audit_events audit_events_append_only; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER audit_events_append_only BEFORE DELETE OR UPDATE ON workspace.audit_events FOR EACH ROW EXECUTE FUNCTION workspace.audit_events_is_append_only();


--
-- Name: audit_events audit_events_chain; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER audit_events_chain BEFORE INSERT ON workspace.audit_events FOR EACH ROW EXECUTE FUNCTION workspace.audit_events_chain();


--
-- Name: files files_append_only; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER files_append_only BEFORE DELETE OR UPDATE ON workspace.files FOR EACH ROW EXECUTE FUNCTION workspace.files_are_append_only();


--
-- Name: members member_default_role; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER member_default_role AFTER INSERT ON workspace.members FOR EACH ROW EXECUTE FUNCTION public.assign_default_member_role();


--
-- Name: member_roles member_role_workspace_guard; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER member_role_workspace_guard BEFORE INSERT OR UPDATE ON workspace.member_roles FOR EACH ROW EXECUTE FUNCTION public.enforce_member_role_workspace();


--
-- Name: member_roles one_root_per_workspace; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER one_root_per_workspace BEFORE INSERT OR UPDATE ON workspace.member_roles FOR EACH ROW EXECUTE FUNCTION workspace.one_root_per_workspace();


--
-- Name: sessions sign_in_keeps_the_account; Type: TRIGGER; Schema: workspace; Owner: -
--

CREATE TRIGGER sign_in_keeps_the_account AFTER INSERT ON workspace.sessions FOR EACH ROW EXECUTE FUNCTION registry.sign_in_keeps_the_account();


--
-- Name: platform_settings_history platform_settings_history_changed_by_fkey; Type: FK CONSTRAINT; Schema: platform; Owner: -
--

ALTER TABLE ONLY platform.platform_settings_history
    ADD CONSTRAINT platform_settings_history_changed_by_fkey FOREIGN KEY (changed_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: announcements announcements_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.announcements
    ADD CONSTRAINT announcements_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: app_versions app_versions_app_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.app_versions
    ADD CONSTRAINT app_versions_app_id_fkey FOREIGN KEY (app_id) REFERENCES registry.apps(id) ON DELETE CASCADE;


--
-- Name: feature_flag_overrides feature_flag_overrides_flag_key_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.feature_flag_overrides
    ADD CONSTRAINT feature_flag_overrides_flag_key_fkey FOREIGN KEY (flag_key) REFERENCES registry.feature_flags(key) ON DELETE CASCADE;


--
-- Name: feature_flag_overrides feature_flag_overrides_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.feature_flag_overrides
    ADD CONSTRAINT feature_flag_overrides_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: local_apps local_apps_app_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.local_apps
    ADD CONSTRAINT local_apps_app_id_fkey FOREIGN KEY (app_id) REFERENCES registry.apps(id) ON DELETE CASCADE;


--
-- Name: login_challenges login_challenges_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.login_challenges
    ADD CONSTRAINT login_challenges_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: notification_email_mutes notification_email_mutes_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notification_email_mutes
    ADD CONSTRAINT notification_email_mutes_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: notifications notifications_sender_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notifications
    ADD CONSTRAINT notifications_sender_workspace_id_fkey FOREIGN KEY (sender_workspace_id) REFERENCES registry.workspaces(id) ON DELETE SET NULL;


--
-- Name: notifications notifications_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.notifications
    ADD CONSTRAINT notifications_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: passkey_ceremonies passkey_ceremonies_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.passkey_ceremonies
    ADD CONSTRAINT passkey_ceremonies_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: phone_codes phone_codes_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.phone_codes
    ADD CONSTRAINT phone_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: usage_events usage_events_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.usage_events
    ADD CONSTRAINT usage_events_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: user_connectors user_connectors_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_connectors
    ADD CONSTRAINT user_connectors_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_eid_identities user_eid_identities_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_eid_identities
    ADD CONSTRAINT user_eid_identities_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_items user_items_provider_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_items
    ADD CONSTRAINT user_items_provider_workspace_id_fkey FOREIGN KEY (provider_workspace_id) REFERENCES registry.workspaces(id) ON DELETE SET NULL;


--
-- Name: user_items user_items_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_items
    ADD CONSTRAINT user_items_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_passkeys user_passkeys_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_passkeys
    ADD CONSTRAINT user_passkeys_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_received user_received_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_received
    ADD CONSTRAINT user_received_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_recovery_codes user_recovery_codes_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_recovery_codes
    ADD CONSTRAINT user_recovery_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_skills user_skills_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_skills
    ADD CONSTRAINT user_skills_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_sso_identities user_sso_identities_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_sso_identities
    ADD CONSTRAINT user_sso_identities_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: user_totp user_totp_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.user_totp
    ADD CONSTRAINT user_totp_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: workspace_app_access workspace_app_access_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspace_app_access
    ADD CONSTRAINT workspace_app_access_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: workspace_quotas workspace_quotas_workspace_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspace_quotas
    ADD CONSTRAINT workspace_quotas_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: workspaces workspaces_founded_by_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspaces
    ADD CONSTRAINT workspaces_founded_by_fkey FOREIGN KEY (founded_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: workspaces workspaces_owner_user_id_fkey; Type: FK CONSTRAINT; Schema: registry; Owner: -
--

ALTER TABLE ONLY registry.workspaces
    ADD CONSTRAINT workspaces_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: access_change_events access_change_events_actor_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.access_change_events
    ADD CONSTRAINT access_change_events_actor_user_id_fkey FOREIGN KEY (actor_user_id) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: access_change_events access_change_events_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.access_change_events
    ADD CONSTRAINT access_change_events_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: ai_knowledge ai_knowledge_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.ai_knowledge
    ADD CONSTRAINT ai_knowledge_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: ai_prompts ai_prompts_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.ai_prompts
    ADD CONSTRAINT ai_prompts_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: app_installations app_installations_app_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.app_installations
    ADD CONSTRAINT app_installations_app_id_fkey FOREIGN KEY (app_id) REFERENCES registry.apps(id) ON DELETE CASCADE;


--
-- Name: app_installations app_installations_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.app_installations
    ADD CONSTRAINT app_installations_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: audit_events audit_events_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.audit_events
    ADD CONSTRAINT audit_events_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: conversation_shares conversation_shares_conversation_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversation_shares
    ADD CONSTRAINT conversation_shares_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES workspace.conversations(id) ON DELETE CASCADE;


--
-- Name: conversations conversations_member_fk; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.conversations
    ADD CONSTRAINT conversations_member_fk FOREIGN KEY (workspace_id, user_id) REFERENCES workspace.members(workspace_id, user_id) ON DELETE CASCADE;


--
-- Name: email_verifications email_verifications_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.email_verifications
    ADD CONSTRAINT email_verifications_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: email_verifications email_verifications_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.email_verifications
    ADD CONSTRAINT email_verifications_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: files files_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.files
    ADD CONSTRAINT files_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: installation_events installation_events_installation_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.installation_events
    ADD CONSTRAINT installation_events_installation_id_fkey FOREIGN KEY (installation_id) REFERENCES workspace.app_installations(id) ON DELETE CASCADE;


--
-- Name: member_instructions member_instructions_workspace_id_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_instructions
    ADD CONSTRAINT member_instructions_workspace_id_user_id_fkey FOREIGN KEY (workspace_id, user_id) REFERENCES workspace.members(workspace_id, user_id) ON DELETE CASCADE;


--
-- Name: member_invitations member_invitations_invited_by_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_invited_by_fkey FOREIGN KEY (invited_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: member_invitations member_invitations_revoked_by_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_revoked_by_fkey FOREIGN KEY (revoked_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: member_invitations member_invitations_role_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_role_id_fkey FOREIGN KEY (role_id) REFERENCES workspace.roles(id) ON DELETE SET NULL;


--
-- Name: member_invitations member_invitations_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: member_invitations member_invitations_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_invitations
    ADD CONSTRAINT member_invitations_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: member_roles member_roles_member_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_roles
    ADD CONSTRAINT member_roles_member_id_fkey FOREIGN KEY (member_id) REFERENCES workspace.members(id) ON DELETE CASCADE;


--
-- Name: member_roles member_roles_role_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.member_roles
    ADD CONSTRAINT member_roles_role_id_fkey FOREIGN KEY (role_id) REFERENCES workspace.roles(id) ON DELETE CASCADE;


--
-- Name: members members_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.members
    ADD CONSTRAINT members_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: members members_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.members
    ADD CONSTRAINT members_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: message_feedback message_feedback_message_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.message_feedback
    ADD CONSTRAINT message_feedback_message_id_fkey FOREIGN KEY (message_id) REFERENCES workspace.messages(id) ON DELETE CASCADE;


--
-- Name: message_files message_files_message_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.message_files
    ADD CONSTRAINT message_files_message_id_fkey FOREIGN KEY (message_id) REFERENCES workspace.messages(id) ON DELETE CASCADE;


--
-- Name: messages messages_conversation_fk; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.messages
    ADD CONSTRAINT messages_conversation_fk FOREIGN KEY (conversation_id, workspace_id, user_id) REFERENCES workspace.conversations(id, workspace_id, user_id) ON DELETE CASCADE;


--
-- Name: messages messages_parent_fk; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.messages
    ADD CONSTRAINT messages_parent_fk FOREIGN KEY (parent_id, conversation_id) REFERENCES workspace.messages(id, conversation_id) ON DELETE CASCADE;


--
-- Name: oauth2_authorization_codes oauth2_authorization_codes_client_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_authorization_codes
    ADD CONSTRAINT oauth2_authorization_codes_client_id_fkey FOREIGN KEY (client_id) REFERENCES workspace.oauth2_clients(client_id) ON DELETE CASCADE;


--
-- Name: oauth2_authorization_codes oauth2_authorization_codes_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_authorization_codes
    ADD CONSTRAINT oauth2_authorization_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: oauth2_authorization_codes oauth2_authorization_codes_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_authorization_codes
    ADD CONSTRAINT oauth2_authorization_codes_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: oauth2_clients oauth2_clients_created_by_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_clients
    ADD CONSTRAINT oauth2_clients_created_by_fkey FOREIGN KEY (created_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: oauth2_clients oauth2_clients_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_clients
    ADD CONSTRAINT oauth2_clients_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: oauth2_consents oauth2_consents_client_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_consents
    ADD CONSTRAINT oauth2_consents_client_id_fkey FOREIGN KEY (client_id) REFERENCES workspace.oauth2_clients(client_id) ON DELETE CASCADE;


--
-- Name: oauth2_consents oauth2_consents_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_consents
    ADD CONSTRAINT oauth2_consents_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: oauth2_consents oauth2_consents_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_consents
    ADD CONSTRAINT oauth2_consents_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: oauth2_tokens oauth2_tokens_client_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_client_id_fkey FOREIGN KEY (client_id) REFERENCES workspace.oauth2_clients(client_id) ON DELETE CASCADE;


--
-- Name: oauth2_tokens oauth2_tokens_parent_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_parent_id_fkey FOREIGN KEY (parent_id) REFERENCES workspace.oauth2_tokens(id) ON DELETE CASCADE;


--
-- Name: oauth2_tokens oauth2_tokens_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: oauth2_tokens oauth2_tokens_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_tokens
    ADD CONSTRAINT oauth2_tokens_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: oauth2_workspace_consents oauth2_workspace_consents_client_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_workspace_consents
    ADD CONSTRAINT oauth2_workspace_consents_client_id_fkey FOREIGN KEY (client_id) REFERENCES workspace.oauth2_clients(client_id) ON DELETE CASCADE;


--
-- Name: oauth2_workspace_consents oauth2_workspace_consents_granted_by_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_workspace_consents
    ADD CONSTRAINT oauth2_workspace_consents_granted_by_fkey FOREIGN KEY (granted_by) REFERENCES registry.users(id) ON DELETE SET NULL;


--
-- Name: oauth2_workspace_consents oauth2_workspace_consents_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.oauth2_workspace_consents
    ADD CONSTRAINT oauth2_workspace_consents_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: prompts prompts_workspace_id_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.prompts
    ADD CONSTRAINT prompts_workspace_id_user_id_fkey FOREIGN KEY (workspace_id, user_id) REFERENCES workspace.members(workspace_id, user_id) ON DELETE CASCADE;


--
-- Name: role_permissions role_permissions_permission_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.role_permissions
    ADD CONSTRAINT role_permissions_permission_id_fkey FOREIGN KEY (permission_id) REFERENCES registry.permissions(id) ON DELETE CASCADE;


--
-- Name: role_permissions role_permissions_role_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.role_permissions
    ADD CONSTRAINT role_permissions_role_id_fkey FOREIGN KEY (role_id) REFERENCES workspace.roles(id) ON DELETE CASCADE;


--
-- Name: roles roles_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.roles
    ADD CONSTRAINT roles_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: sessions sessions_member_fk; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.sessions
    ADD CONSTRAINT sessions_member_fk FOREIGN KEY (workspace_id, user_id) REFERENCES workspace.members(workspace_id, user_id) ON DELETE CASCADE;


--
-- Name: sessions sessions_user_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES registry.users(id) ON DELETE CASCADE;


--
-- Name: sessions sessions_workspace_id_fkey; Type: FK CONSTRAINT; Schema: workspace; Owner: -
--

ALTER TABLE ONLY workspace.sessions
    ADD CONSTRAINT sessions_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES registry.workspaces(id) ON DELETE CASCADE;


--
-- Name: workspaces a_workspace_is_changed_by_its_own; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY a_workspace_is_changed_by_its_own ON registry.workspaces FOR UPDATE TO gerege_nexus_workspace USING ((id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid)) WITH CHECK ((id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: announcements; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.announcements ENABLE ROW LEVEL SECURITY;

--
-- Name: feature_flag_overrides; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.feature_flag_overrides ENABLE ROW LEVEL SECURITY;

--
-- Name: notification_email_mutes; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.notification_email_mutes ENABLE ROW LEVEL SECURITY;

--
-- Name: notifications; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.notifications ENABLE ROW LEVEL SECURITY;

--
-- Name: phone_codes; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.phone_codes ENABLE ROW LEVEL SECURITY;

--
-- Name: announcements platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.announcements TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: feature_flag_overrides platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.feature_flag_overrides TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: notification_email_mutes platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.notification_email_mutes TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: notifications platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.notifications TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: phone_codes platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.phone_codes TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: usage_events platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.usage_events TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_connectors platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_connectors TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_eid_identities platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_eid_identities TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_items platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_items TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_received platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_received TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_skills platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_skills TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_sso_identities platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.user_sso_identities TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: users platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.users TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: workspace_app_access platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.workspace_app_access TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: workspace_quotas platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.workspace_quotas TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: workspaces platform_path; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY platform_path ON registry.workspaces TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: workspaces the_door_is_public; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY the_door_is_public ON registry.workspaces FOR SELECT TO gerege_nexus_public USING (((type)::text = 'team'::text));


--
-- Name: usage_events; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.usage_events ENABLE ROW LEVEL SECURITY;

--
-- Name: user_connectors; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_connectors ENABLE ROW LEVEL SECURITY;

--
-- Name: user_eid_identities user_deletes_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_deletes_self ON registry.user_eid_identities FOR DELETE TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_sso_identities user_deletes_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_deletes_self ON registry.user_sso_identities FOR DELETE TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: users user_deletes_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_deletes_self ON registry.users FOR DELETE TO gerege_nexus_workspace USING ((id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_eid_identities; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_eid_identities ENABLE ROW LEVEL SECURITY;

--
-- Name: user_eid_identities user_inserts_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_inserts_self ON registry.user_eid_identities FOR INSERT TO gerege_nexus_workspace WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_sso_identities user_inserts_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_inserts_self ON registry.user_sso_identities FOR INSERT TO gerege_nexus_workspace WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: users user_inserts_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_inserts_self ON registry.users FOR INSERT TO gerege_nexus_workspace WITH CHECK ((id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: notification_email_mutes user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.notification_email_mutes TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: notifications user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.notifications TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_connectors user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_connectors TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_eid_identities user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_eid_identities FOR SELECT TO gerege_nexus_workspace USING (((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid) OR (EXISTS ( SELECT 1
   FROM workspace.members m
  WHERE (m.user_id = user_eid_identities.user_id)))));


--
-- Name: user_items user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_items TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_received user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_received TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_skills user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_skills TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_sso_identities user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.user_sso_identities FOR SELECT TO gerege_nexus_workspace USING (((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid) OR (EXISTS ( SELECT 1
   FROM workspace.members m
  WHERE (m.user_id = user_sso_identities.user_id)))));


--
-- Name: users user_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_isolation ON registry.users FOR SELECT TO gerege_nexus_workspace USING (((id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid) OR (EXISTS ( SELECT 1
   FROM workspace.members m
  WHERE (m.user_id = users.id)))));


--
-- Name: user_items; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_items ENABLE ROW LEVEL SECURITY;

--
-- Name: user_received; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_received ENABLE ROW LEVEL SECURITY;

--
-- Name: user_skills; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_skills ENABLE ROW LEVEL SECURITY;

--
-- Name: user_sso_identities; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.user_sso_identities ENABLE ROW LEVEL SECURITY;

--
-- Name: user_eid_identities user_updates_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_updates_self ON registry.user_eid_identities FOR UPDATE TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: user_sso_identities user_updates_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_updates_self ON registry.user_sso_identities FOR UPDATE TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: users user_updates_self; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY user_updates_self ON registry.users FOR UPDATE TO gerege_nexus_workspace USING ((id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: users; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.users ENABLE ROW LEVEL SECURITY;

--
-- Name: workspace_app_access; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.workspace_app_access ENABLE ROW LEVEL SECURITY;

--
-- Name: announcements workspace_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspace_isolation ON registry.announcements FOR SELECT TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid)));


--
-- Name: feature_flag_overrides workspace_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspace_isolation ON registry.feature_flag_overrides FOR SELECT TO gerege_nexus_workspace USING ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: usage_events workspace_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspace_isolation ON registry.usage_events FOR SELECT TO gerege_nexus_workspace USING ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: workspace_app_access workspace_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspace_isolation ON registry.workspace_app_access FOR SELECT TO gerege_nexus_workspace USING ((workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))));


--
-- Name: workspace_quotas workspace_isolation; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspace_isolation ON registry.workspace_quotas FOR SELECT TO gerege_nexus_workspace USING ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: workspace_quotas; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.workspace_quotas ENABLE ROW LEVEL SECURITY;

--
-- Name: workspaces; Type: ROW SECURITY; Schema: registry; Owner: -
--

ALTER TABLE registry.workspaces ENABLE ROW LEVEL SECURITY;

--
-- Name: workspaces workspaces_are_read_across; Type: POLICY; Schema: registry; Owner: -
--

CREATE POLICY workspaces_are_read_across ON registry.workspaces FOR SELECT TO gerege_nexus_workspace USING (true);


--
-- Name: access_change_events; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.access_change_events ENABLE ROW LEVEL SECURITY;

--
-- Name: ai_knowledge; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.ai_knowledge ENABLE ROW LEVEL SECURITY;

--
-- Name: ai_prompts; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.ai_prompts ENABLE ROW LEVEL SECURITY;

--
-- Name: app_installations; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.app_installations ENABLE ROW LEVEL SECURITY;

--
-- Name: audit_events; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.audit_events ENABLE ROW LEVEL SECURITY;

--
-- Name: conversation_shares; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.conversation_shares ENABLE ROW LEVEL SECURITY;

--
-- Name: conversations; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.conversations ENABLE ROW LEVEL SECURITY;

--
-- Name: email_verifications; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.email_verifications ENABLE ROW LEVEL SECURITY;

--
-- Name: files; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.files ENABLE ROW LEVEL SECURITY;

--
-- Name: installation_events; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.installation_events ENABLE ROW LEVEL SECURITY;

--
-- Name: member_instructions; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.member_instructions ENABLE ROW LEVEL SECURITY;

--
-- Name: member_invitations; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.member_invitations ENABLE ROW LEVEL SECURITY;

--
-- Name: member_roles; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.member_roles ENABLE ROW LEVEL SECURITY;

--
-- Name: members; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.members ENABLE ROW LEVEL SECURITY;

--
-- Name: message_feedback; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.message_feedback ENABLE ROW LEVEL SECURITY;

--
-- Name: message_files; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.message_files ENABLE ROW LEVEL SECURITY;

--
-- Name: messages; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.messages ENABLE ROW LEVEL SECURITY;

--
-- Name: oauth2_authorization_codes; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.oauth2_authorization_codes ENABLE ROW LEVEL SECURITY;

--
-- Name: oauth2_clients; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.oauth2_clients ENABLE ROW LEVEL SECURITY;

--
-- Name: oauth2_consents; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.oauth2_consents ENABLE ROW LEVEL SECURITY;

--
-- Name: oauth2_tokens; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.oauth2_tokens ENABLE ROW LEVEL SECURITY;

--
-- Name: oauth2_workspace_consents; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.oauth2_workspace_consents ENABLE ROW LEVEL SECURITY;

--
-- Name: conversation_shares owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.conversation_shares TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: conversations owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.conversations TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: member_instructions owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.member_instructions TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: message_feedback owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.message_feedback TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: message_files owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.message_files TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: messages owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.messages TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: prompts owner_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY owner_isolation ON workspace.prompts TO gerege_nexus_workspace USING (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid))) WITH CHECK (((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid) AND (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)));


--
-- Name: installation_events parent_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY parent_isolation ON workspace.installation_events TO gerege_nexus_workspace USING ((EXISTS ( SELECT 1
   FROM workspace.app_installations p
  WHERE (p.id = installation_events.installation_id)))) WITH CHECK ((EXISTS ( SELECT 1
   FROM workspace.app_installations p
  WHERE (p.id = installation_events.installation_id))));


--
-- Name: member_roles parent_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY parent_isolation ON workspace.member_roles TO gerege_nexus_workspace USING ((EXISTS ( SELECT 1
   FROM workspace.members p
  WHERE (p.id = member_roles.member_id)))) WITH CHECK ((EXISTS ( SELECT 1
   FROM workspace.members p
  WHERE (p.id = member_roles.member_id))));


--
-- Name: role_permissions parent_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY parent_isolation ON workspace.role_permissions TO gerege_nexus_workspace USING ((EXISTS ( SELECT 1
   FROM workspace.roles p
  WHERE (p.id = role_permissions.role_id)))) WITH CHECK ((EXISTS ( SELECT 1
   FROM workspace.roles p
  WHERE (p.id = role_permissions.role_id))));


--
-- Name: access_change_events platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.access_change_events TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: ai_knowledge platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.ai_knowledge TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: ai_prompts platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.ai_prompts TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: app_installations platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.app_installations TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: audit_events platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.audit_events TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: conversation_shares platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.conversation_shares TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: conversations platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.conversations TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: email_verifications platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.email_verifications TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: files platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.files TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: installation_events platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.installation_events TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: member_instructions platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.member_instructions TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: member_invitations platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.member_invitations TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: member_roles platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.member_roles TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: members platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.members TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: message_feedback platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.message_feedback TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: message_files platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.message_files TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: messages platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.messages TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: oauth2_authorization_codes platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.oauth2_authorization_codes TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: oauth2_clients platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.oauth2_clients TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: oauth2_consents platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.oauth2_consents TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: oauth2_tokens platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.oauth2_tokens TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: oauth2_workspace_consents platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.oauth2_workspace_consents TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: prompts platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.prompts TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: role_permissions platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.role_permissions TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: roles platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.roles TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: sessions platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.sessions TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: user_app_installations platform_path; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY platform_path ON workspace.user_app_installations TO gerege_nexus_api USING (true) WITH CHECK (true);


--
-- Name: prompts; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.prompts ENABLE ROW LEVEL SECURITY;

--
-- Name: role_permissions; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.role_permissions ENABLE ROW LEVEL SECURITY;

--
-- Name: roles; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.roles ENABLE ROW LEVEL SECURITY;

--
-- Name: sessions; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.sessions ENABLE ROW LEVEL SECURITY;

--
-- Name: user_app_installations; Type: ROW SECURITY; Schema: workspace; Owner: -
--

ALTER TABLE workspace.user_app_installations ENABLE ROW LEVEL SECURITY;

--
-- Name: audit_events user_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY user_isolation ON workspace.audit_events TO gerege_nexus_workspace USING (((workspace_id IS NULL) AND ((user_id)::text = NULLIF(current_setting('app.current_user'::text, true), ''::text)))) WITH CHECK (((workspace_id IS NULL) AND ((user_id)::text = NULLIF(current_setting('app.current_user'::text, true), ''::text))));


--
-- Name: user_app_installations user_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY user_isolation ON workspace.user_app_installations TO gerege_nexus_workspace USING ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)) WITH CHECK ((user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid));


--
-- Name: access_change_events workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.access_change_events TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: ai_knowledge workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.ai_knowledge TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: ai_prompts workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.ai_prompts TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: app_installations workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.app_installations TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: audit_events workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.audit_events TO gerege_nexus_workspace USING ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid)) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: email_verifications workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.email_verifications TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: files workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.files TO gerege_nexus_workspace USING ((workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid])))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: member_invitations workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.member_invitations TO gerege_nexus_workspace USING ((workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid])))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: members workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.members TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: oauth2_authorization_codes workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.oauth2_authorization_codes TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: oauth2_clients workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.oauth2_clients TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: oauth2_consents workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.oauth2_consents TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: oauth2_tokens workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.oauth2_tokens TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: oauth2_workspace_consents workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.oauth2_workspace_consents TO gerege_nexus_workspace USING ((workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid])))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: roles workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.roles TO gerege_nexus_workspace USING (((workspace_id IS NULL) OR (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid]))))) WITH CHECK ((workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid));


--
-- Name: sessions workspace_isolation; Type: POLICY; Schema: workspace; Owner: -
--

CREATE POLICY workspace_isolation ON workspace.sessions TO gerege_nexus_workspace USING (
CASE
    WHEN (workspace_id IS NULL) THEN (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)
    ELSE (workspace_id = ANY (COALESCE((NULLIF(current_setting('app.allowed_workspaces'::text, true), ''::text))::uuid[], ARRAY[(NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid])))
END);


--
-- Name: SCHEMA platform; Type: ACL; Schema: -; Owner: -
--

GRANT USAGE ON SCHEMA platform TO gerege_nexus_api;


--
-- Name: SCHEMA public; Type: ACL; Schema: -; Owner: -
--

GRANT USAGE ON SCHEMA public TO monitoring;
GRANT USAGE ON SCHEMA public TO gerege_nexus_workspace;
GRANT USAGE ON SCHEMA public TO gerege_nexus_api;


--
-- Name: SCHEMA registry; Type: ACL; Schema: -; Owner: -
--

GRANT USAGE ON SCHEMA registry TO gerege_nexus_workspace;
GRANT USAGE ON SCHEMA registry TO gerege_nexus_api;
GRANT USAGE ON SCHEMA registry TO gerege_nexus_public;


--
-- Name: SCHEMA workspace; Type: ACL; Schema: -; Owner: -
--

GRANT USAGE ON SCHEMA workspace TO gerege_nexus_workspace;
GRANT USAGE ON SCHEMA workspace TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_in(cstring); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_in(cstring) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_out(public.gtrgm); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_out(public.gtrgm) TO gerege_nexus_api;


--
-- Name: FUNCTION assign_default_member_role(); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.assign_default_member_role() TO gerege_nexus_api;


--
-- Name: FUNCTION enforce_member_role_workspace(); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.enforce_member_role_workspace() TO gerege_nexus_api;


--
-- Name: FUNCTION gin_extract_query_trgm(text, internal, smallint, internal, internal, internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gin_extract_query_trgm(text, internal, smallint, internal, internal, internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gin_extract_value_trgm(text, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gin_extract_value_trgm(text, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gin_trgm_consistent(internal, smallint, text, integer, internal, internal, internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gin_trgm_consistent(internal, smallint, text, integer, internal, internal, internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gin_trgm_triconsistent(internal, smallint, text, integer, internal, internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gin_trgm_triconsistent(internal, smallint, text, integer, internal, internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_compress(internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_compress(internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_consistent(internal, text, smallint, oid, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_consistent(internal, text, smallint, oid, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_decompress(internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_decompress(internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_distance(internal, text, smallint, oid, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_distance(internal, text, smallint, oid, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_options(internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_options(internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_penalty(internal, internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_penalty(internal, internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_picksplit(internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_picksplit(internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_same(public.gtrgm, public.gtrgm, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_same(public.gtrgm, public.gtrgm, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION gtrgm_union(internal, internal); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.gtrgm_union(internal, internal) TO gerege_nexus_api;


--
-- Name: FUNCTION seed_workspace_access_roles(); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.seed_workspace_access_roles() TO gerege_nexus_api;


--
-- Name: FUNCTION set_limit(real); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.set_limit(real) TO gerege_nexus_api;


--
-- Name: FUNCTION show_limit(); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.show_limit() TO gerege_nexus_api;


--
-- Name: FUNCTION show_trgm(text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.show_trgm(text) TO gerege_nexus_api;


--
-- Name: FUNCTION similarity(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.similarity(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION similarity_dist(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.similarity_dist(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION similarity_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.similarity_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION strict_word_similarity(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.strict_word_similarity(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION strict_word_similarity_commutator_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.strict_word_similarity_commutator_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION strict_word_similarity_dist_commutator_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.strict_word_similarity_dist_commutator_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION strict_word_similarity_dist_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.strict_word_similarity_dist_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION strict_word_similarity_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.strict_word_similarity_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION word_similarity(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.word_similarity(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION word_similarity_commutator_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.word_similarity_commutator_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION word_similarity_dist_commutator_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.word_similarity_dist_commutator_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION word_similarity_dist_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.word_similarity_dist_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION word_similarity_op(text, text); Type: ACL; Schema: public; Owner: -
--

GRANT ALL ON FUNCTION public.word_similarity_op(text, text) TO gerege_nexus_api;


--
-- Name: FUNCTION cancel_workspace_deletion(p_user_id uuid, p_workspace_id uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.cancel_workspace_deletion(p_user_id uuid, p_workspace_id uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.cancel_workspace_deletion(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.cancel_workspace_deletion(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_check(p_session character varying, p_token_hash character varying); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_check(p_session character varying, p_token_hash character varying) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_check(p_session character varying, p_token_hash character varying) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_check(p_session character varying, p_token_hash character varying) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_consume(p_session character varying, p_token_hash character varying); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_consume(p_session character varying, p_token_hash character varying) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_consume(p_session character varying, p_token_hash character varying) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_consume(p_session character varying, p_token_hash character varying) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_open(p_session character varying, p_token_hash character varying, p_expires timestamp with time zone); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_open(p_session character varying, p_token_hash character varying, p_expires timestamp with time zone) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_open(p_session character varying, p_token_hash character varying, p_expires timestamp with time zone) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_open(p_session character varying, p_token_hash character varying, p_expires timestamp with time zone) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_record(p_session character varying, p_token_hash character varying, p_user uuid, p_workspace uuid, p_challenge character varying); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_record(p_session character varying, p_token_hash character varying, p_user uuid, p_workspace uuid, p_challenge character varying) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_record(p_session character varying, p_token_hash character varying, p_user uuid, p_workspace uuid, p_challenge character varying) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_record(p_session character varying, p_token_hash character varying, p_user uuid, p_workspace uuid, p_challenge character varying) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_refinish(p_session character varying, p_token_hash character varying, p_within interval); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_refinish(p_session character varying, p_token_hash character varying, p_within interval) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_refinish(p_session character varying, p_token_hash character varying, p_within interval) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_refinish(p_session character varying, p_token_hash character varying, p_within interval) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_flow_reopen(p_session character varying, p_token_hash character varying); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_flow_reopen(p_session character varying, p_token_hash character varying) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_flow_reopen(p_session character varying, p_token_hash character varying) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.eid_flow_reopen(p_session character varying, p_token_hash character varying) TO gerege_nexus_workspace;


--
-- Name: FUNCTION eid_rp_pending_get(p_session character varying); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_rp_pending_get(p_session character varying) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_rp_pending_get(p_session character varying) TO gerege_nexus_workspace;
GRANT ALL ON FUNCTION registry.eid_rp_pending_get(p_session character varying) TO gerege_nexus_api;


--
-- Name: FUNCTION eid_rp_pending_put(p_session character varying, p_record jsonb, p_expires timestamp with time zone); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.eid_rp_pending_put(p_session character varying, p_record jsonb, p_expires timestamp with time zone) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.eid_rp_pending_put(p_session character varying, p_record jsonb, p_expires timestamp with time zone) TO gerege_nexus_workspace;
GRANT ALL ON FUNCTION registry.eid_rp_pending_put(p_session character varying, p_record jsonb, p_expires timestamp with time zone) TO gerege_nexus_api;


--
-- Name: FUNCTION create_team(p_user_id uuid, p_name text); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.create_team(p_user_id uuid, p_name text) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.create_team(p_user_id uuid, p_name text) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.create_team(p_user_id uuid, p_name text) TO gerege_nexus_workspace;


--
-- Name: FUNCTION founded_workspaces(p_user_id uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.founded_workspaces(p_user_id uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.founded_workspaces(p_user_id uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.founded_workspaces(p_user_id uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION leave_workspace(p_user_id uuid, p_workspace_id uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.leave_workspace(p_user_id uuid, p_workspace_id uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.leave_workspace(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.leave_workspace(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION link_eid_identity(p_user uuid, p_civil_id character varying, p_reg_number character varying, p_user_etsi character varying, p_given_name character varying, p_surname character varying, p_claims jsonb); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.link_eid_identity(p_user uuid, p_civil_id character varying, p_reg_number character varying, p_user_etsi character varying, p_given_name character varying, p_surname character varying, p_claims jsonb) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.link_eid_identity(p_user uuid, p_civil_id character varying, p_reg_number character varying, p_user_etsi character varying, p_given_name character varying, p_surname character varying, p_claims jsonb) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.link_eid_identity(p_user uuid, p_civil_id character varying, p_reg_number character varying, p_user_etsi character varying, p_given_name character varying, p_surname character varying, p_claims jsonb) TO gerege_nexus_workspace;


--
-- Name: FUNCTION live_notifications(); Type: ACL; Schema: registry; Owner: -
--

GRANT ALL ON FUNCTION registry.live_notifications() TO gerege_nexus_api;


--
-- Name: FUNCTION live_recipients(p_workspaces uuid[], p_conversation uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.live_recipients(p_workspaces uuid[], p_conversation uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.live_recipients(p_workspaces uuid[], p_conversation uuid) TO gerege_nexus_api;


--
-- Name: FUNCTION live_send(p_topic text, p_users uuid[]); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.live_send(p_topic text, p_users uuid[]) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.live_send(p_topic text, p_users uuid[]) TO gerege_nexus_api;


--
-- Name: FUNCTION live_users_of(p_workspaces uuid[]); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.live_users_of(p_workspaces uuid[]) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.live_users_of(p_workspaces uuid[]) TO gerege_nexus_api;


--
-- Name: FUNCTION notify(p_user_id uuid, p_app_id text, p_key text, p_kind text, p_title jsonb, p_body jsonb, p_link text, p_send_email boolean); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.notify(p_user_id uuid, p_app_id text, p_key text, p_kind text, p_title jsonb, p_body jsonb, p_link text, p_send_email boolean) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.notify(p_user_id uuid, p_app_id text, p_key text, p_kind text, p_title jsonb, p_body jsonb, p_link text, p_send_email boolean) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.notify(p_user_id uuid, p_app_id text, p_key text, p_kind text, p_title jsonb, p_body jsonb, p_link text, p_send_email boolean) TO gerege_nexus_workspace;


--
-- Name: FUNCTION oauth2_signing_keys_public(); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.oauth2_signing_keys_public() FROM PUBLIC;
GRANT ALL ON FUNCTION registry.oauth2_signing_keys_public() TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.oauth2_signing_keys_public() TO gerege_nexus_workspace;


--
-- Name: FUNCTION own_eid_identity(p_user uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.own_eid_identity(p_user uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.own_eid_identity(p_user uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.own_eid_identity(p_user uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION own_password(p_user uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.own_password(p_user uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.own_password(p_user uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.own_password(p_user uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION phone_change_unverifies(); Type: ACL; Schema: registry; Owner: -
--

GRANT ALL ON FUNCTION registry.phone_change_unverifies() TO gerege_nexus_api;


--
-- Name: FUNCTION publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text) TO gerege_nexus_workspace;
GRANT ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text) TO gerege_nexus_api;


--
-- Name: FUNCTION publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text, p_screen text, p_decide text); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text, p_screen text, p_decide text) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text, p_screen text, p_decide text) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.publish_user_item(p_user_id uuid, p_provider_workspace_id uuid, p_source_app text, p_source_ref text, p_code text, p_status text, p_answer text, p_screen text, p_decide text) TO gerege_nexus_workspace;


--
-- Name: FUNCTION root_stays_root(); Type: ACL; Schema: registry; Owner: -
--

GRANT ALL ON FUNCTION registry.root_stays_root() TO gerege_nexus_api;


--
-- Name: FUNCTION schedule_account_deletion(p_user_id uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.schedule_account_deletion(p_user_id uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.schedule_account_deletion(p_user_id uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.schedule_account_deletion(p_user_id uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.schedule_workspace_deletion(p_user_id uuid, p_workspace_id uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION sign_in_keeps_the_account(); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.sign_in_keeps_the_account() FROM PUBLIC;
GRANT ALL ON FUNCTION registry.sign_in_keeps_the_account() TO gerege_nexus_api;


--
-- Name: FUNCTION workspace_inbox(p_workspace uuid); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.workspace_inbox(p_workspace uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.workspace_inbox(p_workspace uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.workspace_inbox(p_workspace uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION workspace_outbox(p_workspace uuid, p_locale text); Type: ACL; Schema: registry; Owner: -
--

REVOKE ALL ON FUNCTION registry.workspace_outbox(p_workspace uuid, p_locale text) FROM PUBLIC;
GRANT ALL ON FUNCTION registry.workspace_outbox(p_workspace uuid, p_locale text) TO gerege_nexus_api;
GRANT ALL ON FUNCTION registry.workspace_outbox(p_workspace uuid, p_locale text) TO gerege_nexus_workspace;


--
-- Name: FUNCTION administers_workspace(p_workspace uuid, p_user uuid); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.administers_workspace(p_workspace uuid, p_user uuid) FROM PUBLIC;


--
-- Name: FUNCTION audit_chain_verify(p_workspace uuid); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.audit_chain_verify(p_workspace uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.audit_chain_verify(p_workspace uuid) TO gerege_nexus_api;


--
-- Name: FUNCTION audit_event_digest(p_prev bytea, p_id uuid, p_workspace uuid, p_user character varying, p_action character varying, p_resource character varying, p_details jsonb, p_created timestamp with time zone, p_seq bigint); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.audit_event_digest(p_prev bytea, p_id uuid, p_workspace uuid, p_user character varying, p_action character varying, p_resource character varying, p_details jsonb, p_created timestamp with time zone, p_seq bigint) FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.audit_event_digest(p_prev bytea, p_id uuid, p_workspace uuid, p_user character varying, p_action character varying, p_resource character varying, p_details jsonb, p_created timestamp with time zone, p_seq bigint) TO gerege_nexus_api;


--
-- Name: FUNCTION audit_events_chain(); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.audit_events_chain() FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.audit_events_chain() TO gerege_nexus_api;


--
-- Name: FUNCTION audit_events_is_append_only(); Type: ACL; Schema: workspace; Owner: -
--

GRANT ALL ON FUNCTION workspace.audit_events_is_append_only() TO gerege_nexus_api;


--
-- Name: FUNCTION audit_events_workspace_exists(p_workspace uuid); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.audit_events_workspace_exists(p_workspace uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.audit_events_workspace_exists(p_workspace uuid) TO gerege_nexus_api;
GRANT ALL ON FUNCTION workspace.audit_events_workspace_exists(p_workspace uuid) TO gerege_nexus_workspace;


--
-- Name: FUNCTION files_are_append_only(); Type: ACL; Schema: workspace; Owner: -
--

GRANT ALL ON FUNCTION workspace.files_are_append_only() TO gerege_nexus_api;


--
-- Name: FUNCTION one_root_per_workspace(); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.one_root_per_workspace() FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.one_root_per_workspace() TO gerege_nexus_api;


--
-- Name: FUNCTION revoke_member_invitations_of(p_member uuid); Type: ACL; Schema: workspace; Owner: -
--

REVOKE ALL ON FUNCTION workspace.revoke_member_invitations_of(p_member uuid) FROM PUBLIC;
GRANT ALL ON FUNCTION workspace.revoke_member_invitations_of(p_member uuid) TO gerege_nexus_workspace;


--
-- Name: TABLE module_jobs; Type: ACL; Schema: platform; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE platform.module_jobs TO gerege_nexus_api;


--
-- Name: TABLE packages; Type: ACL; Schema: platform; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE platform.packages TO gerege_nexus_api;


--
-- Name: TABLE platform_credentials; Type: ACL; Schema: platform; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE platform.platform_credentials TO gerege_nexus_api;


--
-- Name: TABLE platform_settings_history; Type: ACL; Schema: platform; Owner: -
--

GRANT SELECT,INSERT ON TABLE platform.platform_settings_history TO gerege_nexus_api;


--
-- Name: TABLE announcements; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.announcements TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.announcements TO gerege_nexus_api;


--
-- Name: TABLE app_audience; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.app_audience TO gerege_nexus_api;
GRANT SELECT ON TABLE registry.app_audience TO gerege_nexus_workspace;


--
-- Name: TABLE app_versions; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.app_versions TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.app_versions TO gerege_nexus_api;


--
-- Name: TABLE apps; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.apps TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.apps TO gerege_nexus_api;


--
-- Name: TABLE core_apps; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.core_apps TO gerege_nexus_api;


--
-- Name: TABLE countries; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.countries TO gerege_nexus_api;
GRANT SELECT ON TABLE registry.countries TO gerege_nexus_workspace;


--
-- Name: TABLE eid_flows; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.eid_flows TO gerege_nexus_api;


--
-- Name: TABLE eid_rp_pending; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.eid_rp_pending TO gerege_nexus_api;


--
-- Name: TABLE eid_sign_state; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.eid_sign_state TO gerege_nexus_api;


--
-- Name: TABLE feature_flag_overrides; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.feature_flag_overrides TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.feature_flag_overrides TO gerege_nexus_api;


--
-- Name: TABLE feature_flags; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.feature_flags TO gerege_nexus_api;


--
-- Name: TABLE identity_binding_sessions; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.identity_binding_sessions TO gerege_nexus_api;


--
-- Name: TABLE local_apps; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.local_apps TO gerege_nexus_api;
GRANT SELECT ON TABLE registry.local_apps TO gerege_nexus_workspace;


--
-- Name: TABLE login_challenges; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.login_challenges TO gerege_nexus_api;


--
-- Name: TABLE notification_email_mutes; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.notification_email_mutes TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE ON TABLE registry.notification_email_mutes TO gerege_nexus_workspace;


--
-- Name: TABLE notifications; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.notifications TO gerege_nexus_api;
GRANT SELECT ON TABLE registry.notifications TO gerege_nexus_workspace;


--
-- Name: COLUMN notifications.read_at; Type: ACL; Schema: registry; Owner: -
--

GRANT UPDATE(read_at) ON TABLE registry.notifications TO gerege_nexus_workspace;


--
-- Name: TABLE oauth2_signing_keys; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.oauth2_signing_keys TO gerege_nexus_api;


--
-- Name: TABLE passkey_ceremonies; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.passkey_ceremonies TO gerege_nexus_api;


--
-- Name: TABLE permissions; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.permissions TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.permissions TO gerege_nexus_api;


--
-- Name: TABLE phone_codes; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.phone_codes TO gerege_nexus_api;


--
-- Name: TABLE platform_settings; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.platform_settings TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.platform_settings TO gerege_nexus_api;


--
-- Name: TABLE usage_events; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.usage_events TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.usage_events TO gerege_nexus_api;


--
-- Name: TABLE user_connectors; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_connectors TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_connectors TO gerege_nexus_workspace;


--
-- Name: TABLE user_eid_identities; Type: ACL; Schema: registry; Owner: -
--

GRANT INSERT,DELETE,UPDATE ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_eid_identities TO gerege_nexus_api;


--
-- Name: COLUMN user_eid_identities.user_id; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(user_id) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: COLUMN user_eid_identities.user_etsi; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(user_etsi) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: COLUMN user_eid_identities.given_name; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(given_name) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: COLUMN user_eid_identities.surname; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(surname) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: COLUMN user_eid_identities.linked_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(linked_at) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: COLUMN user_eid_identities.last_seen_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(last_seen_at) ON TABLE registry.user_eid_identities TO gerege_nexus_workspace;


--
-- Name: TABLE user_items; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.user_items TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_items TO gerege_nexus_api;


--
-- Name: TABLE user_passkeys; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_passkeys TO gerege_nexus_api;


--
-- Name: TABLE user_received; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_received TO gerege_nexus_api;
GRANT SELECT,DELETE ON TABLE registry.user_received TO gerege_nexus_workspace;


--
-- Name: COLUMN user_received.read_at; Type: ACL; Schema: registry; Owner: -
--

GRANT UPDATE(read_at) ON TABLE registry.user_received TO gerege_nexus_workspace;


--
-- Name: TABLE user_recovery_codes; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_recovery_codes TO gerege_nexus_api;


--
-- Name: TABLE user_skills; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_skills TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_skills TO gerege_nexus_workspace;


--
-- Name: TABLE user_sso_identities; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_sso_identities TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_sso_identities TO gerege_nexus_api;


--
-- Name: TABLE user_totp; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.user_totp TO gerege_nexus_api;


--
-- Name: TABLE users; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.users TO gerege_nexus_api;


--
-- Name: COLUMN users.id; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(id) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.email; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(email),UPDATE(email) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.name; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(name),UPDATE(name) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.is_admin; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(is_admin) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.created_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(created_at) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.failed_login_attempts; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(failed_login_attempts) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.locked_until; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(locked_until) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.phone; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(phone),UPDATE(phone) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.locale; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(locale),UPDATE(locale) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.timezone; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(timezone),UPDATE(timezone) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.active; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(active) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.ge_id; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(ge_id) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.username; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(username),UPDATE(username) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.password_set_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(password_set_at) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.deletion_scheduled_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(deletion_scheduled_at) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: COLUMN users.phone_verified_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(phone_verified_at) ON TABLE registry.users TO gerege_nexus_workspace;


--
-- Name: TABLE workspace_app_access; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.workspace_app_access TO gerege_nexus_api;
GRANT SELECT ON TABLE registry.workspace_app_access TO gerege_nexus_workspace;


--
-- Name: TABLE workspace_quotas; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT ON TABLE registry.workspace_quotas TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.workspace_quotas TO gerege_nexus_api;


--
-- Name: TABLE workspaces; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT,UPDATE ON TABLE registry.workspaces TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE registry.workspaces TO gerege_nexus_api;


--
-- Name: COLUMN workspaces.id; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(id) ON TABLE registry.workspaces TO gerege_nexus_public;


--
-- Name: COLUMN workspaces.slug; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(slug) ON TABLE registry.workspaces TO gerege_nexus_public;


--
-- Name: COLUMN workspaces.name; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(name) ON TABLE registry.workspaces TO gerege_nexus_public;


--
-- Name: COLUMN workspaces.suspended_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(suspended_at) ON TABLE registry.workspaces TO gerege_nexus_public;


--
-- Name: COLUMN workspaces.deletion_scheduled_at; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(deletion_scheduled_at) ON TABLE registry.workspaces TO gerege_nexus_public;


--
-- Name: COLUMN workspaces.type; Type: ACL; Schema: registry; Owner: -
--

GRANT SELECT(type) ON TABLE registry.workspaces TO gerege_nexus_public;




--
-- Name: TABLE access_change_events; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.access_change_events TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.access_change_events TO gerege_nexus_api;


--
-- Name: TABLE ai_knowledge; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.ai_knowledge TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.ai_knowledge TO gerege_nexus_api;


--
-- Name: TABLE ai_prompts; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.ai_prompts TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.ai_prompts TO gerege_nexus_api;


--
-- Name: TABLE app_installations; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.app_installations TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.app_installations TO gerege_nexus_api;


--
-- Name: TABLE audit_events; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT ON TABLE workspace.audit_events TO gerege_nexus_workspace;
GRANT SELECT,INSERT ON TABLE workspace.audit_events TO gerege_nexus_api;


--
-- Name: TABLE conversation_shares; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.conversation_shares TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE ON TABLE workspace.conversation_shares TO gerege_nexus_workspace;


--
-- Name: TABLE conversations; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.conversations TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE ON TABLE workspace.conversations TO gerege_nexus_workspace;


--
-- Name: COLUMN conversations.title; Type: ACL; Schema: workspace; Owner: -
--

GRANT UPDATE(title) ON TABLE workspace.conversations TO gerege_nexus_workspace;


--
-- Name: COLUMN conversations.pinned; Type: ACL; Schema: workspace; Owner: -
--

GRANT UPDATE(pinned) ON TABLE workspace.conversations TO gerege_nexus_workspace;


--
-- Name: COLUMN conversations.updated_at; Type: ACL; Schema: workspace; Owner: -
--

GRANT UPDATE(updated_at) ON TABLE workspace.conversations TO gerege_nexus_workspace;


--
-- Name: COLUMN conversations.archived; Type: ACL; Schema: workspace; Owner: -
--

GRANT UPDATE(archived) ON TABLE workspace.conversations TO gerege_nexus_workspace;


--
-- Name: TABLE email_verifications; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.email_verifications TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.email_verifications TO gerege_nexus_api;


--
-- Name: TABLE files; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT ON TABLE workspace.files TO gerege_nexus_workspace;
GRANT SELECT,INSERT ON TABLE workspace.files TO gerege_nexus_api;


--
-- Name: TABLE installation_events; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.installation_events TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.installation_events TO gerege_nexus_api;


--
-- Name: TABLE member_instructions; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.member_instructions TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.member_instructions TO gerege_nexus_workspace;


--
-- Name: TABLE member_invitations; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.member_invitations TO gerege_nexus_api;
GRANT SELECT,INSERT,UPDATE ON TABLE workspace.member_invitations TO gerege_nexus_workspace;


--
-- Name: TABLE member_roles; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.member_roles TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.member_roles TO gerege_nexus_api;


--
-- Name: TABLE members; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.members TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.members TO gerege_nexus_api;


--
-- Name: TABLE message_feedback; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.message_feedback TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.message_feedback TO gerege_nexus_workspace;


--
-- Name: TABLE message_files; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.message_files TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE ON TABLE workspace.message_files TO gerege_nexus_workspace;


--
-- Name: TABLE messages; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.messages TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE ON TABLE workspace.messages TO gerege_nexus_workspace;


--
-- Name: TABLE oauth2_authorization_codes; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_authorization_codes TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_authorization_codes TO gerege_nexus_api;


--
-- Name: TABLE oauth2_clients; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_clients TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_clients TO gerege_nexus_api;


--
-- Name: TABLE oauth2_consents; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_consents TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_consents TO gerege_nexus_api;


--
-- Name: TABLE oauth2_tokens; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_tokens TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_tokens TO gerege_nexus_api;


--
-- Name: TABLE oauth2_workspace_consents; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_workspace_consents TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.oauth2_workspace_consents TO gerege_nexus_workspace;


--
-- Name: TABLE prompts; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.prompts TO gerege_nexus_api;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.prompts TO gerege_nexus_workspace;


--
-- Name: TABLE role_permissions; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.role_permissions TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.role_permissions TO gerege_nexus_api;


--
-- Name: TABLE roles; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.roles TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.roles TO gerege_nexus_api;


--
-- Name: TABLE sessions; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.sessions TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.sessions TO gerege_nexus_api;


--
-- Name: TABLE user_app_installations; Type: ACL; Schema: workspace; Owner: -
--

GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.user_app_installations TO gerege_nexus_workspace;
GRANT SELECT,INSERT,DELETE,UPDATE ON TABLE workspace.user_app_installations TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR SEQUENCES; Type: DEFAULT ACL; Schema: platform; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA platform GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR FUNCTIONS; Type: DEFAULT ACL; Schema: platform; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA platform GRANT ALL ON FUNCTIONS TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR TABLES; Type: DEFAULT ACL; Schema: platform; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA platform GRANT SELECT,INSERT,DELETE,UPDATE ON TABLES TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR SEQUENCES; Type: DEFAULT ACL; Schema: public; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_api;
ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_workspace;


--
-- Name: DEFAULT PRIVILEGES FOR FUNCTIONS; Type: DEFAULT ACL; Schema: public; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT ALL ON FUNCTIONS TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR TABLES; Type: DEFAULT ACL; Schema: public; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT SELECT,INSERT,DELETE,UPDATE ON TABLES TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR SEQUENCES; Type: DEFAULT ACL; Schema: registry; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA registry GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR FUNCTIONS; Type: DEFAULT ACL; Schema: registry; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA registry GRANT ALL ON FUNCTIONS TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR TABLES; Type: DEFAULT ACL; Schema: registry; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA registry GRANT SELECT,INSERT,DELETE,UPDATE ON TABLES TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR SEQUENCES; Type: DEFAULT ACL; Schema: workspace; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA workspace GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_api;
ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA workspace GRANT SELECT,USAGE ON SEQUENCES TO gerege_nexus_workspace;


--
-- Name: DEFAULT PRIVILEGES FOR FUNCTIONS; Type: DEFAULT ACL; Schema: workspace; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA workspace GRANT ALL ON FUNCTIONS TO gerege_nexus_api;


--
-- Name: DEFAULT PRIVILEGES FOR TABLES; Type: DEFAULT ACL; Schema: workspace; Owner: -
--

ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA workspace GRANT SELECT,INSERT,DELETE,UPDATE ON TABLES TO gerege_nexus_api;


--
-- PostgreSQL database dump complete
--


-- Hardening (2026-12-20): what the workspace role may write is narrowed to
-- what its handlers write. The permissive policies above decide which rows a
-- workspace sees; these restrictive ones are ANDed with them, so a member's
-- connection cannot rewrite rows it may only read.
--
-- A session is the person's own: a member's connection may revoke one (it
-- deactivates a member) and keep its own last use, never write who a session
-- belongs to or open one for somebody else.
REVOKE UPDATE ON TABLE workspace.sessions FROM gerege_nexus_workspace;
GRANT UPDATE (revoked_at, last_seen_at) ON TABLE workspace.sessions TO gerege_nexus_workspace;
CREATE POLICY a_session_is_opened_for_oneself ON workspace.sessions AS RESTRICTIVE FOR INSERT TO gerege_nexus_workspace
    WITH CHECK (user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid);

-- Deployment-wide rows (workspace_id NULL) are read by every workspace and
-- written by none: changing or removing one, or claiming it by setting its
-- workspace (a catalogue app's OAuth client), is the platform's.
CREATE POLICY own_rows_are_changed ON workspace.ai_knowledge AS RESTRICTIVE FOR UPDATE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);
CREATE POLICY own_rows_are_removed ON workspace.ai_knowledge AS RESTRICTIVE FOR DELETE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);
CREATE POLICY own_rows_are_changed ON workspace.ai_prompts AS RESTRICTIVE FOR UPDATE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);
CREATE POLICY own_rows_are_removed ON workspace.ai_prompts AS RESTRICTIVE FOR DELETE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);
CREATE POLICY own_rows_are_changed ON workspace.oauth2_clients AS RESTRICTIVE FOR UPDATE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);
CREATE POLICY own_rows_are_removed ON workspace.oauth2_clients AS RESTRICTIVE FOR DELETE TO gerege_nexus_workspace
    USING (workspace_id = (NULLIF(current_setting('app.current_workspace'::text, true), ''::text))::uuid);

-- A workspace's own row: its administrators rename it (profile/workspace.go).
-- Suspension, deletion, type and owner are the platform's, or a definer
-- function's that checks who asks.
REVOKE UPDATE ON TABLE registry.workspaces FROM gerege_nexus_workspace;
GRANT UPDATE (name) ON TABLE registry.workspaces TO gerege_nexus_workspace;

-- One person's grants, codes and pending address checks are
-- theirs within the workspace, not every member's.
-- A token is minted for oneself; revoking is a workspace's (withdrawing its
-- consent ends every member's tokens for the app), and nothing else is written.
CREATE POLICY a_persons_own ON workspace.oauth2_tokens AS RESTRICTIVE FOR INSERT TO gerege_nexus_workspace
    WITH CHECK (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid);
REVOKE UPDATE ON TABLE workspace.oauth2_tokens FROM gerege_nexus_workspace;
GRANT UPDATE (revoked_at) ON TABLE workspace.oauth2_tokens TO gerege_nexus_workspace;
CREATE POLICY a_persons_own ON workspace.oauth2_consents AS RESTRICTIVE TO gerege_nexus_workspace
    USING (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)
    WITH CHECK (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid);
CREATE POLICY a_persons_own ON workspace.oauth2_authorization_codes AS RESTRICTIVE TO gerege_nexus_workspace
    USING (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)
    WITH CHECK (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid);
CREATE POLICY a_persons_own ON workspace.email_verifications AS RESTRICTIVE TO gerege_nexus_workspace
    USING (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid)
    WITH CHECK (user_id IS NULL OR user_id = (NULLIF(current_setting('app.current_user'::text, true), ''::text))::uuid);

-- goose's own table exists before this file runs, so pg_dump (which left it
-- out) did not carry the rights the migrations gave on it.
GRANT SELECT ON public.goose_db_version TO gerege_nexus_workspace, gerege_nexus_api;
GRANT SELECT, USAGE ON SEQUENCE public.goose_db_version_id_seq TO gerege_nexus_workspace, gerege_nexus_api;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    RAISE EXCEPTION 'the baseline cannot be migrated down; restore a backup instead';
END
$$;
-- +goose StatementEnd
