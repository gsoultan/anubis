package authzrquery

import (
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/runtime"
)

// RoleRow is a role with its application slug, the shape ListRoles/GetRole
// return. ApplicationSlug is null when the role is tenant-wide (LEFT JOIN).
type RoleRow struct {
	ID                string
	TenantID          string
	Name              string
	Description       string
	IsSystem          bool
	AllowedRealmKinds []string
	AssignableAt      []string
	ApplicationID     runtime.Null[string]
	ApplicationSlug   runtime.Null[string]
	// Retired from the catalog (0044). Live roles carry NULL.
	DeprecatedAt runtime.Null[time.Time]
	// Everything the role allows, through roles it includes too.
	PermissionCount int32
}

// ListRoles is the TENANT's roles: what its own people can be given. Who may
// ADMINISTER the tenant is never here — that is platform_assignments
// (ADR-0011), a different population in different tables. $2 is an optional
// name filter.
var ListRoles = storm.SQL[RoleRow](`
SELECT r.id::text AS id, r.tenant_id::text AS tenant_id, r.name, r.description,
       r.is_system, r.allowed_realm_kinds, r.assignable_at,
       r.application_id::text AS application_id,
       a.slug AS application_slug, r.deprecated_at,
       (SELECT count(*)::int FROM role_permissions_effective e WHERE e.role_id = r.id) AS permission_count
FROM roles r
LEFT JOIN applications a ON a.id = r.application_id
WHERE r.tenant_id = $1
  AND ($2::text IS NULL OR r.name ILIKE '%' || $2 || '%')
ORDER BY r.name`)

// GetRole fetches one role by id within its tenant.
var GetRole = storm.SQL[RoleRow](`
SELECT r.id::text AS id, r.tenant_id::text AS tenant_id, r.name, r.description,
       r.is_system, r.allowed_realm_kinds, r.assignable_at,
       r.application_id::text AS application_id,
       a.slug AS application_slug, r.deprecated_at,
       (SELECT count(*)::int FROM role_permissions_effective e WHERE e.role_id = r.id) AS permission_count
FROM roles r
LEFT JOIN applications a ON a.id = r.application_id
WHERE r.id = $1 AND r.tenant_id = $2`)

// GetRoleByName has no declaration: RoleByName is a generated builder query
// over the rmodel projection (rgen/role), the native half of the migration.

// CreatedRoleRow is a fresh role's id.
type CreatedRoleRow struct {
	ID string
}

// CreateRole mirrors the sqlc statement exactly, nullable application and all.
var CreateRole = storm.SQL[CreatedRoleRow](`
INSERT INTO roles (tenant_id, name, description, application_id, is_system,
                   allowed_realm_kinds, assignable_at)
VALUES ($1, $2, $3, $4, $5, $6::text[], $7::text[])
RETURNING id::text AS id`)

// UpdateRole edits a non-system role's mutable fields. $1 id, $2 tenant.
var UpdateRole = storm.SQLExec(`
UPDATE roles
SET description = $3,
    allowed_realm_kinds = $4::text[],
    assignable_at = $5::text[],
    updated_at = now()
WHERE id = $1 AND tenant_id = $2 AND NOT is_system`)

// ParentRow is one direct parent in the composition graph.
type ParentRow struct {
	ParentID string
}

// ListRoleParents lists a role's direct parents.
var ListRoleParents = storm.SQL[ParentRow](`
SELECT parent_id::text AS parent_id FROM role_parents WHERE role_id = $1`)

// DeleteRoleParents clears a role's parent set before a replace.
var DeleteRoleParents = storm.SQLExec(`
DELETE FROM role_parents WHERE role_id = $1`)

// InsertRoleParent adds one composition edge.
var InsertRoleParent = storm.SQLExec(`
INSERT INTO role_parents (role_id, parent_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING`)

// PatternRow is one permission pattern.
type PatternRow struct {
	Pattern string
}

// ListRolePatterns lists a role's permission patterns.
var ListRolePatterns = storm.SQL[PatternRow](`
SELECT pattern FROM role_permission_patterns WHERE role_id = $1
ORDER BY pattern`)

// DeleteRolePatterns clears a role's pattern set before a replace.
var DeleteRolePatterns = storm.SQLExec(`
DELETE FROM role_permission_patterns WHERE role_id = $1`)

// InsertRolePattern adds one pattern.
var InsertRolePattern = storm.SQLExec(`
INSERT INTO role_permission_patterns (role_id, pattern)
VALUES ($1, $2)
ON CONFLICT DO NOTHING`)

// DeleteRolePermissions clears a role's direct permission set.
var DeleteRolePermissions = storm.SQLExec(`
DELETE FROM role_permissions WHERE role_id = $1`)

// InsertRolePermission adds one direct permission.
var InsertRolePermission = storm.SQLExec(`
INSERT INTO role_permissions (role_id, permission_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING`)

// DoneRow is a maintenance call's completion marker.
type DoneRow struct {
	Done bool
}

// RecomputeRoleEffective rebuilds one role's effective permission set. The
// function returns void; IS NULL turns that into a scannable boolean, because
// storm.SQLExec (rightly) refuses statements whose descriptor has columns.
var RecomputeRoleEffective = storm.SQL[DoneRow](`
SELECT (role_recompute_effective($1) IS NULL) AS done`)

// RoleIDRow is one role id.
type RoleIDRow struct {
	RoleID string
}

// RolesBelow finds descendants in the composition graph: every role that
// inherits (directly or transitively) from this one and therefore needs its
// effective set recomputed.
var RolesBelow = storm.SQL[RoleIDRow](`
WITH RECURSIVE down AS (
    SELECT rp.role_id FROM role_parents rp WHERE rp.parent_id = $1
    UNION
    SELECT rp.role_id FROM role_parents rp JOIN down d ON rp.parent_id = d.role_id
)
SELECT DISTINCT role_id::text AS role_id FROM down`)

// EffectiveRow is one effective permission and the role that conferred it.
type EffectiveRow struct {
	PermissionKey runtime.Null[string]
	ViaRole       string
}

// GetRoleEffective lists a role's effective permissions with provenance.
//
// The join on the SUBJECT role is what scopes this to a tenant. Without it the
// role id was taken on trust from the request, and the answer -- another
// tenant's permission keys and the names of the roles conferring them -- is
// their access model. ListRolesUsingPattern below has always filtered
// r.tenant_id; this query simply never did.
var GetRoleEffective = storm.SQL[EffectiveRow](`
SELECT p.key AS permission_key, vr.name AS via_role
FROM role_permissions_effective rpe
JOIN roles r ON r.id = rpe.role_id AND r.tenant_id = $2
JOIN permissions p ON p.id = rpe.permission_id
JOIN roles vr ON vr.id = rpe.via_role_id
WHERE rpe.role_id = $1
ORDER BY p.key`)

// ListRolesUsingPattern finds every role with a pattern in the tenant: after
// the permission catalog changes, each may match differently and needs
// recomputation.
var ListRolesUsingPattern = storm.SQL[RoleIDRow](`
SELECT DISTINCT rp.role_id::text AS role_id
FROM role_permission_patterns rp
JOIN roles r ON r.id = rp.role_id
WHERE r.tenant_id = $1`)

// --- the catalog side of a role ----------------------------------------------

// UpsertSystemRole installs or refreshes a role a manifest declares.
//
// UpdateRole above deliberately refuses system roles (`AND NOT is_system`):
// a manifest owns them and an operator must not edit them by hand. That left
// the apply path with no way to change one either, so a document that renamed
// a description or re-declared a retired role changed nothing — sync that
// only ever adds is not sync.
//
// The conditional DO UPDATE is the guard: if the name is already taken by a
// role somebody created by hand, or by another application's, no row is
// updated and none is returned. The caller says so out loud rather than
// quietly capturing a role the manifest does not own.
var UpsertSystemRole = storm.SQL[CreatedRoleRow](`
INSERT INTO roles (tenant_id, name, description, application_id, is_system,
                   allowed_realm_kinds)
VALUES ($1, $2, $3, $4, true, $5::text[])
ON CONFLICT (tenant_id, name) DO UPDATE
    SET description = EXCLUDED.description,
        allowed_realm_kinds = EXCLUDED.allowed_realm_kinds,
        deprecated_at = NULL,
        updated_at = now()
    WHERE roles.is_system AND roles.application_id = EXCLUDED.application_id
RETURNING id::text AS id`)

// DeprecatedRoleRow is the name of a role this apply retired.
type DeprecatedRoleRow struct{ Name string }

// DeprecateRolesExcept retires the manifest roles this document stopped
// naming. Deprecated is not revoked: authorize() never reads the column, so
// every grant already naming the role decides exactly as it did — what stops
// is granting it to anybody new (trigger grants_role_live, 0044).
//
// `is_system` is not an optimisation. A role an operator created by hand
// inside this application is theirs, and a document that does not mention it
// is not evidence they wanted it gone.
var DeprecateRolesExcept = storm.SQL[DeprecatedRoleRow](`
UPDATE roles
SET deprecated_at = now(), updated_at = now()
WHERE application_id = $1
  AND is_system
  AND deprecated_at IS NULL
  -- COALESCE, because an EMPTY keep-list arrives as NULL and
  -- NOT (id = ANY(NULL)) is NULL — which excludes every row and quietly
  -- retires nothing, the exact opposite of what "keep none" asks for.
  AND NOT (id = ANY(COALESCE($2::uuid[], '{}')))
RETURNING name`)
