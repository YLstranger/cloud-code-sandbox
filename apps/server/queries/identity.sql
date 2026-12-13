-- name: AddUser :exec
INSERT INTO users (username,password_hash) VALUES ($1,$2);

-- name: FindUser :one
SELECT id::text AS user_id, username, password_hash FROM users WHERE username=$1;

-- name: Attempt :one
INSERT INTO login_attempts (source, count, expires) VALUES ($1,1,now()+interval '1 minute')
ON CONFLICT(source) DO UPDATE SET
 count=CASE WHEN login_attempts.expires < now() THEN 1 ELSE login_attempts.count+1 END,
 expires=CASE WHEN login_attempts.expires < now() THEN excluded.expires ELSE login_attempts.expires END
RETURNING count;

-- name: PruneAttempts :exec
DELETE FROM login_attempts WHERE expires < now();
