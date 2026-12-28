package referral

import (
	"context"
	"strings"

	"github.com/lnk.by/shared/service/settings"
)

// NormalizeEmail returns the address as the mail provider sees it, for comparisons only (the address is
// always stored as typed). Mirrors the SQL function email_normalize (migration 0051):
//
//  1. trim, lowercase;
//  2. googlemail.com -> gmail.com;
//  3. drop everything from the first '+' in the local part (every domain);
//  4. drop dots in the local part for gmail.com only.
func NormalizeEmail(e string) string {
	s := strings.ToLower(strings.TrimSpace(e))
	at := strings.LastIndex(s, "@")
	if at < 0 {
		return s
	}
	loc, dom := s[:at], s[at+1:]
	if dom == "googlemail.com" {
		dom = "gmail.com"
	}
	if i := strings.Index(loc, "+"); i >= 0 {
		loc = loc[:i]
	}
	if dom == "gmail.com" {
		loc = strings.ReplaceAll(loc, ".", "")
	}
	return loc + "@" + dom
}

// domainOf returns the domain of a normalized address.
func domainOf(norm string) string {
	if at := strings.LastIndex(norm, "@"); at >= 0 {
		return norm[at+1:]
	}
	return ""
}

// freeMail are public mail providers: two people on gmail.com are not colleagues.
var freeMail = map[string]bool{
	"gmail.com": true, "yahoo.com": true, "yahoo.co.uk": true, "ymail.com": true, "outlook.com": true,
	"hotmail.com": true, "hotmail.co.uk": true, "live.com": true, "msn.com": true, "icloud.com": true,
	"me.com": true, "mac.com": true, "aol.com": true, "proton.me": true, "protonmail.com": true, "pm.me": true,
	"gmx.com": true, "gmx.de": true, "gmx.net": true, "web.de": true, "mail.com": true, "zoho.com": true,
	"yandex.ru": true, "yandex.com": true, "ya.ru": true, "mail.ru": true, "bk.ru": true, "inbox.ru": true,
	"list.ru": true, "rambler.ru": true, "walla.co.il": true, "walla.com": true, "fastmail.com": true,
	"tutanota.com": true, "tuta.io": true, "hey.com": true, "qq.com": true, "163.com": true, "126.com": true,
	"naver.com": true, "seznam.cz": true, "wp.pl": true, "o2.pl": true, "libero.it": true, "orange.fr": true,
	"free.fr": true, "laposte.net": true, "t-online.de": true, "bigmir.net": true, "ukr.net": true,
}

// disposable is a short built-in list of throw-away mail domains (extend it with the setting
// referral.extra_disposable_domains; a fuller list is an open question in docs/REFERRALS.md).
var disposable = map[string]bool{
	"mailinator.com": true, "guerrillamail.com": true, "guerrillamail.net": true, "sharklasers.com": true,
	"10minutemail.com": true, "10minutemail.net": true, "tempmail.com": true, "temp-mail.org": true,
	"yopmail.com": true, "yopmail.net": true, "trashmail.com": true, "getnada.com": true, "nada.email": true,
	"dispostable.com": true, "maildrop.cc": true, "throwawaymail.com": true, "fakeinbox.com": true,
	"mintemail.com": true, "mailnesia.com": true, "mohmal.com": true, "emailondeck.com": true,
	"spamgourmet.com": true, "mailcatch.com": true, "tempail.com": true, "tempr.email": true,
	"discard.email": true, "moakt.com": true, "burnermail.io": true, "inboxkitten.com": true,
}

func isFreeMail(ctx context.Context, domain string) bool {
	if freeMail[domain] {
		return true
	}
	for _, d := range settings.Domains(settings.Value(ctx, settings.KeyReferralExtraFreeMail)) {
		if d == domain {
			return true
		}
	}
	return false
}

func isDisposable(ctx context.Context, domain string) bool {
	if disposable[domain] {
		return true
	}
	for _, d := range settings.Domains(settings.Value(ctx, settings.KeyReferralExtraDisposable)) {
		if d == domain {
			return true
		}
	}
	return false
}

// maskEmail shows an address the referrer didn't type: j***@gmail.com.
func maskEmail(e string) string {
	at := strings.LastIndex(e, "@")
	if at <= 0 {
		return "***"
	}
	return e[:1] + "***" + e[at:]
}
