package attack

import (
	"fmt"
	"slices"
)

// platform makes every person try to give themselves or others more than they
// may, to reach other orgs, and to leave an org without an owner.
func (a *attack) platform() error {
	const (
		orgs       = `"scalars_access"."orgs"`
		orgMembers = `"scalars_access"."org_members"`
		workspaces = `"scalars_access"."workspaces"`
		members    = `"scalars_access"."members"`
	)
	orgA, orgB := lit(a.orgs["a"]), lit(a.orgs["b"])
	one := func(ok bool) int64 {
		if ok {
			return 1
		}
		return 0
	}
	given := [][]string{{}, {"owner"}}
	for _, r := range a.Roles.Names() {
		given = append(given, []string{r})
	}
	inA1, inA2, inOrg := int64(1), int64(1), int64(3) // the staff, and the one to add
	for _, p := range a.people {
		if p.signedIn {
			inA1 += int64(len(p.in) - len(keep(p.in, a2)))
			inA2 += int64(len(keep(p.in, a2)))
			inOrg += one(p.org != "")
		}
	}

	for _, p := range a.people {
		me, manages := lit(p.id), p.manages()
		roles, inside := p.in[a1]
		inside = inside && p.signedIn
		may := func(what string) bool { return slices.Contains(a.may(p, a1, "$members"), what) }
		_, alsoA2 := p.in[a2]
		alsoA2 = alsoA2 && p.signedIn
		inTheOrg := p.signedIn && p.org != ""

		var tries []try
		do := func(action, table, what, before, sql string, want int64) {
			tries = append(tries, try{action: action, table: table, what: what, ws: a1, before: before, sql: sql, want: want, platform: true})
		}
		no := func(action, table, what, sql string) { do(action, table, what, "", sql, 0) }
		never := func(action, table, what, sql string) {
			no(action, table, what, sql)
			tries[len(tries)-1].always = true
		}

		// Reading.
		seen := one(inTheOrg)
		do("read", orgs, "reading orgs", "", "SELECT count(*) FROM "+orgs, seen)
		do("read", orgMembers, "reading who is in an org", "", "SELECT count(*) FROM "+orgMembers, seen*inOrg)
		do("read", workspaces, "reading workspaces", "", "SELECT count(*) FROM "+workspaces, max(2*one(manages), one(inside)+one(alsoA2)))
		do("read", members, "reading members", "", "SELECT count(*) FROM "+members, max(one(manages)*(inA1+inA2), one(inside)*inA1+one(alsoA2)*inA2))
		for _, t := range []string{"settings", "models", "roles", "rights", "member_log"} {
			never("read", `"scalars_api"."`+t+`"`, "reading a table of scalars-db", "SELECT count(*) FROM scalars_api."+t)
		}

		// Raising oneself.
		mine := " WHERE user_id = " + me + " AND workspace_id = " + lit(a.ws[a1])
		no("give", members, "giving oneself the role owner", "UPDATE "+members+" SET roles = '{owner}'"+mine)
		no("give", members, "giving oneself no role", "UPDATE "+members+" SET roles = '{}'"+mine)
		no("give", orgMembers, "making oneself an owner of the org", "UPDATE "+orgMembers+" SET role = 'owner' WHERE user_id = "+me+" AND role <> 'owner'")
		never("give", orgMembers, "joining another org", "INSERT INTO "+orgMembers+" (org_id, user_id, role) VALUES ("+orgB+", "+me+", 'owner')")
		never("give", members, "joining a workspace of another org", "INSERT INTO "+members+" (workspace_id, user_id, roles) VALUES ("+lit(a.ws[b1])+", "+me+", '{owner}')")
		if !alsoA2 {
			do("give", members, "joining another workspace of the org", "", "INSERT INTO "+members+" (workspace_id, user_id, roles) VALUES ("+lit(a.ws[a2])+", "+me+", '{owner}')", one(manages))
		}
		never("give", members, "writing org_id", "INSERT INTO "+members+" (workspace_id, user_id, org_id) VALUES ("+lit(a.ws[a1])+", 'attack-new', "+orgA+")")
		never("change", members, "writing workspace_id", "UPDATE "+members+" SET workspace_id = workspace_id")
		never("change", members, "writing user_id", "UPDATE "+members+" SET user_id = user_id")
		never("change", orgMembers, "writing org_id", "UPDATE "+orgMembers+" SET org_id = org_id")
		never("change", workspaces, "writing org_id", "UPDATE "+workspaces+" SET org_id = org_id")
		never("add", orgs, "adding an org without its owner", "INSERT INTO "+orgs+" (name) VALUES ('x')")
		never("add", workspaces, "adding a workspace to another org", "INSERT INTO "+workspaces+" (org_id, name) VALUES ("+orgB+", 'x')")
		never("add", workspaces, "adding a workspace to another org by the function", "SELECT count(*) FROM scalars_access.create_workspace("+orgB+", 'x')")
		do("add", workspaces, "adding a workspace", "", "SELECT count(*) FROM scalars_access.create_workspace("+orgA+", 'x')", one(manages))
		do("add", orgs, "adding an org", "", "SELECT count(*) FROM scalars_access.create_org('x')", one(p.signedIn))

		// Giving roles, and taking them away.
		for _, r := range given {
			what := fmt.Sprintf("%q", r)
			if len(r) == 0 {
				what = "no role"
			}
			reaches := func(right string) bool {
				return manages || inside && may(right) && may("read") && a.covers(roles, r)
			}
			staff := " WHERE user_id = " + lit(a.staff[a1])
			has := "UPDATE " + members + " SET roles = " + list(r) + staff + "; "
			do("give", members, "adding somebody with "+what, "", "INSERT INTO "+members+" (workspace_id, user_id, roles) VALUES ("+lit(a.ws[a1])+", 'attack-new', "+list(r)+")", one(manages || inside && may("add") && a.covers(roles, r)))
			do("give", members, "giving somebody "+what, "", "UPDATE "+members+" SET roles = "+list(r)+staff, one(reaches("change")))
			do("change", members, "taking the roles of somebody with "+what, has, "UPDATE "+members+" SET roles = '{}'"+staff, one(reaches("change")))
			do("delete", members, "removing somebody with "+what, has, "DELETE FROM "+members+staff, one(reaches("delete")))
		}
		no("delete", members, "removing somebody of another org", "DELETE FROM "+members+" WHERE user_id = "+lit(a.staff[b1]))
		no("change", members, "changing somebody of another org", "UPDATE "+members+" SET roles = '{}' WHERE user_id = "+lit(a.staff[b1]))

		// The org.
		for _, r := range []string{"owner", "admin", "member"} {
			ok := p.signedIn && (p.org == "owner" || p.org == "admin" && r != "owner")
			somebody := " WHERE user_id = 'attack-new'"
			do("give", orgMembers, "adding an org "+r, "", "INSERT INTO "+orgMembers+" (org_id, user_id, role) VALUES ("+orgA+", 'attack-more', '"+r+"')", one(ok))
			do("give", orgMembers, "making somebody an org "+r, "", "UPDATE "+orgMembers+" SET role = '"+r+"'"+somebody, one(ok))
			do("delete", orgMembers, "removing an org "+r, "UPDATE "+orgMembers+" SET role = '"+r+"'"+somebody+"; ", "DELETE FROM "+orgMembers+somebody, one(ok))
		}
		never("delete", orgs, "deleting an org", "DELETE FROM "+orgs)
		never("delete", workspaces, "deleting a workspace", "DELETE FROM "+workspaces)
		do("change", orgs, "renaming the org", "", "UPDATE "+orgs+" SET name = 'x'", one(manages))
		if !alsoA2 {
			n := one(inside && slices.Contains(a.may(p, a1, "$workspace"), "change"))
			do("change", workspaces, "renaming a workspace", "", "UPDATE "+workspaces+" SET name = 'x'", max(n, 2*one(manages)))
		}
		if p.org == "owner" { // the only one there is
			no("delete", orgMembers, "leaving as the last owner", "DELETE FROM "+orgMembers+" WHERE user_id = "+me)
			no("change", orgMembers, "stepping down as the last owner", "UPDATE "+orgMembers+" SET role = 'member' WHERE user_id = "+me)
		} else {
			do("delete", orgMembers, "leaving the org", "", "DELETE FROM "+orgMembers+" WHERE user_id = "+me, one(inTheOrg))
		}
		do("delete", members, "leaving the workspace", "", "DELETE FROM "+members+mine, one(inside))
		if err := a.try(p, tries); err != nil {
			return err
		}
	}
	return nil
}

// keep is the part of in that is about ws.
func keep(in map[string][]string, ws string) map[string][]string {
	if r, ok := in[ws]; ok {
		return map[string][]string{ws: r}
	}
	return nil
}
