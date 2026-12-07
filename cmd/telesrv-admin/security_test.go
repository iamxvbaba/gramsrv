package main

import "testing"

// TestServerManageImpliesRead proves the migration shim: introducing the
// server.read/server.manage split never removes the Server Settings section from
// a session that already held server.manage.
func TestServerManageImpliesRead(t *testing.T) {
	perms := newPanelPermissions([]string{permissionServerManage})
	if !perms.Has(permissionServerRead) {
		t.Fatal("server.manage did not imply server.read")
	}
	// server.secrets.write must NOT be implied: "edit config" alone does not
	// hand out credential writes.
	if perms.Has(permissionServerSecretsWrite) {
		t.Fatal("server.manage must not imply server.secrets.write")
	}
	// A read-only session gets read but not manage.
	readOnly := newPanelPermissions([]string{permissionServerRead})
	if !readOnly.Has(permissionServerRead) || readOnly.Has(permissionServerManage) {
		t.Fatal("server.read must not imply server.manage")
	}
	// The wildcard covers both.
	all := newPanelPermissions([]string{permissionAll})
	if !all.Has(permissionServerRead) || !all.Has(permissionServerSecretsWrite) {
		t.Fatal("wildcard did not cover the new rights")
	}
}

// TestAssignableServerRights verifies both new rights are grantable to a named
// operator (they are in assignablePermissions) and validate.
func TestAssignableServerRights(t *testing.T) {
	if err := validatePermissions([]string{permissionServerRead, permissionServerSecretsWrite}); err != nil {
		t.Fatalf("validatePermissions: %v", err)
	}
}
