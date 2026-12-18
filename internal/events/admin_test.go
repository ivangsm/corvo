package events

import "testing"

func TestIsAdminActor(t *testing.T) {
	cases := []struct {
		actor Actor
		want  bool
	}{
		{Actor{Kind: "human", Role: "owner"}, true},
		{Actor{Kind: "human", Role: "admin"}, true},
		{Actor{Kind: " HUMAN ", Role: " Admin "}, true},
		{Actor{Kind: "human", Role: "member"}, false},
		{Actor{Kind: "human", Role: "reviewer"}, false},
		{Actor{Kind: "agent", Role: "owner"}, false},
		{Actor{Kind: "agent", Role: "admin"}, false},
		{Actor{Kind: "system", Role: "owner"}, false},
		{Actor{Kind: "human", Role: ""}, false},
	}
	for _, tc := range cases {
		if got := IsAdminActor(tc.actor); got != tc.want {
			t.Errorf("IsAdminActor(%+v) = %v, want %v", tc.actor, got, tc.want)
		}
	}
}
