package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/tg"
)

func TestCurrentUserReportsTelegramPremium(t *testing.T) {
	for _, premium := range []bool{false, true} {
		client := Client{self: &tg.User{ID: 42, Premium: premium}}
		profile, err := client.CurrentUser(context.Background())
		if err != nil || profile.IsPremium != premium {
			t.Fatalf("premium = %v, want %v, err = %v", profile.IsPremium, premium, err)
		}
	}
}
