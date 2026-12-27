package main

import (
	"os"
	"strings"
	"testing"
)

func TestRegisterSkills(t *testing.T) {
	body, err := os.ReadFile("../../skills/contractor/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skills := map[string]string{}
	if err := registerSkill(skills, string(body)); err != nil || skills["contractor"] != string(body) {
		t.Fatal(err)
	}
	if err := registerSkill(skills, "---\r\nname: test\r\ndescription: Check\r\n---\r\nDo it."); err != nil || !strings.Contains(skills["test"], "Do it.") {
		t.Fatal(err)
	}
	for _, bad := range []string{string(body), "plain prompt", "---\nname: missing\n---\ntext", "---\nname: empty\ndescription: X\n---\n"} {
		if registerSkill(skills, bad) == nil {
			t.Fatal("duplicate or malformed skill accepted")
		}
	}
}
