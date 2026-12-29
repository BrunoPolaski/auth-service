INSERT INTO users (id, email, password_hash)
VALUES ('11111111-1111-1111-1111-111111111111', 'alice@example.com', crypt('spike-password', gen_salt('bf', 4)));

INSERT INTO applications (id, client_id, redirect_uris, allowed_flows, permissions)
VALUES ('22222222-2222-2222-2222-222222222222', 'links-app', ARRAY['http://localhost:9999/callback'],
        ARRAY['authorization_code', 'refresh_token'], ARRAY['links:read', 'links:write', 'links:admin']);

INSERT INTO memberships (user_id, application_id, permissions)
VALUES ('11111111-1111-1111-1111-111111111111', '22222222-2222-2222-2222-222222222222', ARRAY['links:read', 'links:write']);
