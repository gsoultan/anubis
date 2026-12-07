package authzrquery

import (
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/runtime"
)

// AuthorizeRow carries the engine's one-bit answer.
type AuthorizeRow struct {
	Allow bool
}

// Authorize is THE engine call. Semantics live in migrations/0013 (+0009
// gates); Go never re-implements them on the online path.
var Authorize = storm.SQL[AuthorizeRow](`
SELECT authorize($1, $2, $3, $4::jsonb) AS allow`)

// GatedRow is the engine's answer together with the step-up requirements of
// the permission it was asked about.
type GatedRow struct {
	Allow          bool
	RequiresAmr    []string
	MaxAuthAgeSecs int64
}

// AuthorizeGated is Authorize plus the permission's step-up metadata in the
// SAME round trip. An allow always needs both, and asking for them one after
// the other made every allowed decision cost two statements. The decision is
// still authorize() and nothing else; the join only reads what step-up
// evaluates afterwards. (tenant_id, key) is unique, so this is one row, and an
// unknown permission yields empty requirements, as PermissionByKey's miss did.
//
// max_auth_age is read as SECONDS, as the gate's snapshot reads it. Its text
// form has no clock part for a whole number of days ("1 day", "7 days"), and
// parsing that text in Go is how every whole-day requirement went unenforced.
var AuthorizeGated = storm.SQL[GatedRow](`
SELECT authorize($1, $2, $3, $4::jsonb) AS allow,
       COALESCE(p.requires_amr, '{}'::text[]) AS requires_amr,
       COALESCE(extract(epoch FROM p.max_auth_age), 0)::bigint AS max_auth_age_secs
FROM (SELECT 1) AS one
LEFT JOIN permissions p ON p.tenant_id = $2 AND p.key = $3`)

// ExplainRow is the engine's narrated decision.
type ExplainRow struct {
	Detail string
}

// AuthorizeExplain narrates a decision for the debugging screens.
var AuthorizeExplain = storm.SQL[ExplainRow](`
SELECT authorize_explain($1, $2, $3, $4::jsonb)::text AS detail`)

// PermissionMetaRow is the step-up metadata the middleware reads per request.
type PermissionMetaRow struct {
	ID             string
	Key            runtime.Null[string]
	Risk           string
	MinAssurance   int16
	RequiresAmr    []string
	MaxAuthAgeSecs int64
	DeprecatedAt   runtime.Null[time.Time]
}

// GetPermissionByKey feeds PermissionByKey; key is a generated column and
// nullable in the descriptor even though a hit always has one.
var GetPermissionByKey = storm.SQL[PermissionMetaRow](`
SELECT id::text AS id, key, risk, min_assurance, requires_amr,
       COALESCE(extract(epoch FROM max_auth_age), 0)::bigint AS max_auth_age_secs,
       deprecated_at
FROM permissions
WHERE tenant_id = $1 AND key = $2`)

// RoleNameRow is one role name.
type RoleNameRow struct {
	Name string
}

// RolesForIdentity lists the distinct live-grant role names for an identity.
var RolesForIdentity = storm.SQL[RoleNameRow](`
SELECT DISTINCT r.name
FROM grants g
JOIN roles r ON r.id = g.role_id
WHERE g.identity_id = $1 AND g.tenant_id = $2
  AND g.revoked_at IS NULL AND g.valid_from <= now()
  AND (g.valid_until IS NULL OR g.valid_until > now())
ORDER BY r.name`)

// RolesForIdentityInApp lists the live-grant role names that matter in one
// application: a role the app's manifest owns, or a tenant role giving at
// least one live permission of the app. A token issued for that app carries
// these and no others, so one app never learns what a person may do in
// another, and an app's roles are not crowded out of the token's cap by
// roles from elsewhere.
var RolesForIdentityInApp = storm.SQL[RoleNameRow](`
SELECT DISTINCT r.name
FROM grants g
JOIN roles r ON r.id = g.role_id
WHERE g.identity_id = $1 AND g.tenant_id = $2
  AND g.revoked_at IS NULL AND g.valid_from <= now()
  AND (g.valid_until IS NULL OR g.valid_until > now())
  AND (r.application_id = $3::uuid
       OR EXISTS (SELECT 1 FROM role_permissions_effective rpe
                    JOIN permissions p ON p.id = rpe.permission_id
                   WHERE rpe.role_id = r.id
                     AND p.application_id = $3::uuid
                     AND p.deprecated_at IS NULL))
ORDER BY r.name`)

// HoldsRoleInAppRow answers whether a person has any business in an app.
type HoldsRoleInAppRow struct {
	Holds bool
}

// HoldsRoleInApp backs applications.sign_in = 'role_holders' (0057): does
// the person hold a live grant of a role that gives at least one live
// permission of this app? Places do not enter into it: the question is
// whether they may come in at all, and what they then see is authorize()'s.
var HoldsRoleInApp = storm.SQL[HoldsRoleInAppRow](`
SELECT EXISTS (
  SELECT 1 FROM grants g
    JOIN role_permissions_effective rpe ON rpe.role_id = g.role_id
    JOIN permissions p ON p.id = rpe.permission_id
   WHERE g.identity_id = $1 AND g.tenant_id = $2
     AND g.revoked_at IS NULL AND g.valid_from <= now()
     AND (g.valid_until IS NULL OR g.valid_until > now())
     AND p.application_id::text = $3::text AND p.deprecated_at IS NULL
) AS holds`)

// PermissionKeyRow is one effective permission key.
type PermissionKeyRow struct {
	Key runtime.Null[string]
}

// EffectivePermissionsForIdentity lists every live permission key an
// identity's grants confer.
var EffectivePermissionsForIdentity = storm.SQL[PermissionKeyRow](`
SELECT DISTINCT p.key
FROM grants g
JOIN role_permissions_effective rpe ON rpe.role_id = g.role_id
JOIN permissions p ON p.id = rpe.permission_id
WHERE g.identity_id = $1 AND g.tenant_id = $2
  AND g.revoked_at IS NULL AND g.valid_from <= now()
  AND (g.valid_until IS NULL OR g.valid_until > now())
  AND p.deprecated_at IS NULL
ORDER BY p.key`)

// StrictSimRow is the strict dry-run verdict.
type StrictSimRow struct {
	Allow bool
}

// AuthorizeStrictSim is the 0046 decision with ONE axis hypothetically flipped
// to default_effect='deny', so the report can be produced without touching
// scope_axes. Kept textually parallel to migrations/0046 — if that file
// changes, this must change with it (the integration suite asserts parity for
// the axis-unchanged case). $1 identity, $2 tenant, $3 permission (nullable),
// $4 targets jsonb, $5 strict axis.
//
// The dry run is the report an operator reads before making an axis strict,
// so it must count an exclusion the way the live engine will. Left on 0013's
// includes-only aggregate it would have reported allows that the real
// authorize() denies — the one number the report exists to get right.
var AuthorizeStrictSim = storm.SQL[StrictSimRow](`
WITH targets AS MATERIALIZED (
    SELECT t.key AS axis_code, t.value::uuid AS node_id
      FROM jsonb_each_text($4::jsonb) AS t(key, value)
     WHERE t.key NOT LIKE '\_%'
),
candidates AS (
    SELECT g.id, g.self_scoped
      FROM grants g
      JOIN identities i
        ON i.id = g.identity_id AND i.tenant_id = g.tenant_id
      JOIN role_permissions_effective rpe ON rpe.role_id = g.role_id
      JOIN permissions p ON p.id = rpe.permission_id
     WHERE g.identity_id = $1
       AND g.tenant_id   = $2
       AND g.revoked_at IS NULL
       AND g.valid_from <= now()
       AND (g.valid_until IS NULL OR g.valid_until > now())
       AND i.status = 'active'
       AND i.disabled_at IS NULL
       AND i.anonymized_at IS NULL
       AND p.tenant_id = $2
       AND p.key = $3
       AND p.deprecated_at IS NULL
       AND p.min_assurance <= i.assurance_level
),
axis_eval AS (
    -- 0 an exclude covers the target, 1 an include covers it, 2 silent.
    -- min = 1 is "included and not excluded". See migrations/0046.
    SELECT gs.grant_id, gs.axis_code,
           min(CASE WHEN NOT EXISTS (SELECT 1
                         FROM targets t
                         JOIN scope_closure c
                           ON c.descendant_id = t.node_id
                          AND c.ancestor_id   = gs.scope_node_id
                        WHERE t.axis_code = gs.axis_code
                          AND (gs.inherit OR c.depth = 0))   THEN 2
                    WHEN gs.mode = 'exclude'                 THEN 0
                    ELSE                                          1
               END) = 1 AS satisfied
      FROM grant_scopes gs JOIN candidates cd ON cd.id = gs.grant_id
     GROUP BY gs.grant_id, gs.axis_code
)
SELECT EXISTS (
    SELECT 1 FROM candidates cd
     WHERE (NOT cd.self_scoped
            OR ($4::jsonb ? '_owner'
                AND ($4::jsonb->>'_owner')::uuid = $1))
       AND NOT EXISTS (SELECT 1 FROM axis_eval ae
                        WHERE ae.grant_id = cd.id AND NOT ae.satisfied)
       AND NOT EXISTS (SELECT 1 FROM scope_axes a
                        WHERE a.tenant_id = $2
                          AND ((a.default_effect = 'deny' AND a.status = 'active')
                               OR a.code = $5)
                          AND NOT EXISTS (SELECT 1 FROM grant_scopes gs2
                                           WHERE gs2.grant_id = cd.id
                                             AND gs2.axis_code = a.code))
)::boolean AS allow`)

// DecisionDetailRow is one audited decision's snapshotted inputs.
type DecisionDetailRow struct {
	Detail runtime.JSON
}

// SampleAuthorizeDecisions returns recent allow decisions with their
// snapshotted inputs, for strict dry-run replay. The audit writer records
// {subject, permission, targets} in detail.
var SampleAuthorizeDecisions = storm.SQL[DecisionDetailRow](`
SELECT detail
FROM audit_log
WHERE tenant_id = $1
  AND action = 'authorize' AND result = 'allow'
ORDER BY occurred_at DESC
LIMIT $2`)
