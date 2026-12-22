/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package credentials

import (
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// The credentials this platform holds.
//
// Short on purpose. A credential belongs here when an
// administrator (/admin) can actually change what the platform does with it — which means
// something in this process reads it through Get on the path that uses it. A
// name declared here and read from the environment somewhere else would be a
// screen that lies: the operator sets a value, the badge says "database", and
// the integration goes on using the variable.
//
// So the rule for adding one is not "is it a secret" but "did the call site
// move". SSO_DEFAULT_CLIENT_SECRET is deliberately absent: it is read while
// the process boots, and a value changed after that would not be honoured
// until a restart — which is the screen that lies, wearing a different hat.
// The e-ID relying party moved: sign-in and signing rebuild their
// clients when EIDRelyingParty answers differently (identity/eid,
// identity/eidmongolia), so a fresh deployment is connected from /admin.
const (
	// GeminiAPIKey is what the copilot, the voice features and the translation
	// helper authenticate with.
	// #nosec G101 -- the name of a credential, not one: the value is sealed in
	// platform.platform_credentials or read from GEMINI_API_KEY.
	GeminiAPIKey = "ai.gemini_api_key"
	// The keys of the other AI providers settings.AIProvider can choose. Only
	// the chosen one's is read; speech still needs GeminiAPIKey.
	OpenAIAPIKey    = "ai.openai_api_key"    // #nosec G101 -- a name, see GeminiAPIKey above.
	AnthropicAPIKey = "ai.anthropic_api_key" // #nosec G101 -- a name, see GeminiAPIKey above.
	DeepSeekAPIKey  = "ai.deepseek_api_key"  // #nosec G101 -- a name, see GeminiAPIKey above.
	QwenAPIKey      = "ai.qwen_api_key"      // #nosec G101 -- a name, see GeminiAPIKey above.
	// GeregeAPIKey is the Gerege API Gateway's key (api.gerege.mn, X-API-Key):
	// workspaces are opened from its register by registration number, and
	// the platform's mail and SMS codes are sent through it.
	// #nosec G101 -- the name of a credential, not one: see GeminiAPIKey above.
	GeregeAPIKey = "gerege.api_key"
	// GeregeEmailSenderID is the gateway's sender (its sender_id) the
	// platform's mail goes out as.
	GeregeEmailSenderID = "gerege.email_sender_id"
	// EIDRPUUID names this platform to e-ID Mongolia as a relying party.
	EIDRPUUID = "eid.rp_uuid"
	// EIDRPSecret is the relying party's API secret.
	// #nosec G101 -- the name of a credential, not one: see GeminiAPIKey above.
	EIDRPSecret = "eid.rp_secret"
	// EmailVerifyAPIKey is what invitations, password resets and e-mail
	// verification are sent through (the mail rail). Without it nothing is
	// mailed, so a deployment needs it before it opens.
	// #nosec G101 -- the name of a credential, not one: see GeminiAPIKey above.
	EmailVerifyAPIKey = "email.verify_api_key"

	// The Google sign-in button (ssoclient.GoogleLogin). Read on every request
	// like the buttons below; deliberately not the Drive/Meet connector client
	// (GoogleOAuthClientID) — see ssoclient.GoogleLoginConfig.
	GoogleClientID     = "auth.google_client_id"
	GoogleClientSecret = "auth.google_client_secret" // #nosec G101 -- a name, not a credential

	// The sign-in buttons beside Google's (ssoclient.Socials). Read on every
	// request, so a button appears once its switch (settings.AppleLogin and
	// the rest) is on and all of its values here are set.
	AppleClientID        = "auth.apple_client_id"
	AppleTeamID          = "auth.apple_team_id"
	AppleKeyID           = "auth.apple_key_id"
	ApplePrivateKey      = "auth.apple_private_key" // #nosec G101 -- a name, not a credential
	FacebookClientID     = "auth.facebook_client_id"
	FacebookClientSecret = "auth.facebook_client_secret" // #nosec G101 -- a name, not a credential
	XClientID            = "auth.x_client_id"
	XClientSecret        = "auth.x_client_secret" // #nosec G101 -- a name, not a credential
	GitHubClientID       = "auth.github_client_id"
	GitHubClientSecret   = "auth.github_client_secret" // #nosec G101 -- a name, not a credential

)

// EIDRelyingParty is the relying party e-ID is reached as now: the values an
// administrator stored, else EID_RP_UUID and EID_RP_SECRET.
func EIDRelyingParty() (uuid, secret string) {
	return strings.TrimSpace(Get(EIDRPUUID)), strings.TrimSpace(Get(EIDRPSecret))
}

// AIKey is the key of the AI provider chosen now (settings.AIProvider): what
// the copilot calls with, and what "AI is configured" means.
func AIKey() string { return Get(AIKeyFor(settings.Get(settings.AIProvider))) }

// AIKeyFor names the credential a provider is called with.
func AIKeyFor(provider string) string {
	switch provider {
	case settings.AIProviderOpenAI:
		return OpenAIAPIKey
	case settings.AIProviderAnthropic:
		return AnthropicAPIKey
	case settings.AIProviderDeepSeek:
		return DeepSeekAPIKey
	case settings.AIProviderQwen:
		return QwenAPIKey
	}
	return GeminiAPIKey
}

func init() {
	Register(Spec{
		Name:        GeminiAPIKey,
		Env:         "GEMINI_API_KEY",
		Description: "Google AI Studio-гийн түлхүүр. Байхгүй бол Copilot, дуу, орчуулга унтарна.",
		Docs:        "https://aistudio.google.com/apikey",
	})
	Register(Spec{
		Name: OpenAIAPIKey,
		Env:  "OPENAI_API_KEY",
		Description: "OpenAI (GPT)-ийн түлхүүр. AI үйлчилгээ үзүүлэгч openai үед Copilot, " +
			"орчуулга үүгээр ажиллана.",
		Docs: "https://platform.openai.com/api-keys",
	})
	Register(Spec{
		Name: AnthropicAPIKey,
		Env:  "ANTHROPIC_API_KEY",
		Description: "Anthropic (Claude)-ийн түлхүүр. AI үйлчилгээ үзүүлэгч anthropic үед Copilot, " +
			"орчуулга үүгээр ажиллана.",
		Docs: "https://console.anthropic.com/settings/keys",
	})
	Register(Spec{
		Name: DeepSeekAPIKey,
		Env:  "DEEPSEEK_API_KEY",
		Description: "DeepSeek-ийн түлхүүр. AI үйлчилгээ үзүүлэгч deepseek үед Copilot, " +
			"орчуулга үүгээр ажиллана.",
		Docs: "https://platform.deepseek.com/api_keys",
	})
	Register(Spec{
		Name: QwenAPIKey,
		Env:  "DASHSCOPE_API_KEY",
		Description: "Alibaba DashScope (Qwen)-ийн олон улсын түлхүүр. AI үйлчилгээ үзүүлэгч qwen үед " +
			"Copilot, орчуулга үүгээр ажиллана.",
		Docs: "https://bailian.console.alibabacloud.com/?apiKey=1",
	})
	Register(Spec{
		Name: GeregeAPIKey,
		Env:  "GEREGE_API_KEY",
		Description: "Gerege API Gateway (api.gerege.mn)-ийн түлхүүр. Байгууллагыг регистрээр " +
			"бүртгэх, админыг хайх, платформын и-мэйл, утас баталгаажуулах SMS үүгээр явна; " +
			"байхгүй бол байгууллага нээгдэхгүй, и-мэйл, SMS илгээгдэхгүй.",
	})
	Register(Spec{
		Name: GeregeEmailSenderID,
		Env:  "GEREGE_EMAIL_SENDER_ID",
		Description: "Gerege API Gateway-ийн и-мэйл илгээгчийн дугаар (sender_id). Байхгүй бол " +
			"тайлан, мэдэгдэл, и-мэйл солих код илгээгдэхгүй.",
	})
	Register(Spec{
		Name: EmailVerifyAPIKey,
		Env:  "EMAIL_VERIFY_API_KEY",
		Description: "И-мэйл баталгаажуулах үйлчилгээний түлхүүр. Урилга, нууц үг сэргээх, и-мэйл " +
			"баталгаажуулалт үүгээр илгээгдэнэ; байхгүй бол юу ч илгээгдэхгүй.",
	})
	Register(Spec{
		Name: GoogleClientID,
		Env:  "GOOGLE_LOGIN_CLIENT_ID",
		Description: "Google-ээр нэвтрэх товчны OAuth Client ID (Drive, Meet холбогчийн client-оос тусдаа). " +
			"Буцах хаяг (Authorized redirect URI): суулгацын хаяг + /api/v1/auth/google/callback. " +
			"Байхгүй бол Google-ээр нэвтрэх товч гарахгүй.",
		Docs: "https://console.cloud.google.com/apis/credentials",
	})
	Register(Spec{
		Name:        GoogleClientSecret,
		Env:         "GOOGLE_LOGIN_CLIENT_SECRET",
		Description: "Google-ээр нэвтрэх товчны OAuth Client Secret.",
		Docs:        "https://console.cloud.google.com/apis/credentials",
	})
	Register(Spec{
		Name:        AppleClientID,
		Env:         "APPLE_LOGIN_CLIENT_ID",
		Description: "Apple-ийн Services ID (жишээ: mn.gerege.login). Байхгүй бол Apple-ээр нэвтрэх товч гарахгүй.",
		Docs:        "https://developer.apple.com/account/resources/identifiers/list/serviceId",
	})
	Register(Spec{
		Name:        AppleTeamID,
		Env:         "APPLE_LOGIN_TEAM_ID",
		Description: "Apple Developer багийн ID (10 тэмдэгт). Apple-ийн client secret JWT-г үүгээр гаргана.",
		Docs:        "https://developer.apple.com/account",
	})
	Register(Spec{
		Name:        AppleKeyID,
		Env:         "APPLE_LOGIN_KEY_ID",
		Description: "Sign in with Apple түлхүүрийн Key ID (10 тэмдэгт).",
		Docs:        "https://developer.apple.com/account/resources/authkeys/list",
	})
	Register(Spec{
		Name:        ApplePrivateKey,
		Env:         "APPLE_LOGIN_PRIVATE_KEY",
		Description: "Sign in with Apple-ийн .p8 түлхүүрийн агуулга (PEM). Мөр шилжилтгүй буулгасан ч болно.",
		Docs:        "https://developer.apple.com/account/resources/authkeys/list",
	})
	Register(Spec{
		Name:        FacebookClientID,
		Env:         "FACEBOOK_LOGIN_CLIENT_ID",
		Description: "Facebook аппын App ID. Байхгүй бол Facebook-ээр нэвтрэх товч гарахгүй.",
		Docs:        "https://developers.facebook.com/apps",
	})
	Register(Spec{
		Name:        FacebookClientSecret,
		Env:         "FACEBOOK_LOGIN_CLIENT_SECRET",
		Description: "Facebook аппын App Secret.",
		Docs:        "https://developers.facebook.com/apps",
	})
	Register(Spec{
		Name:        XClientID,
		Env:         "X_LOGIN_CLIENT_ID",
		Description: "X (Twitter) аппын OAuth 2.0 Client ID. Байхгүй бол X-ээр нэвтрэх товч гарахгүй.",
		Docs:        "https://developer.x.com/en/portal/dashboard",
	})
	Register(Spec{
		Name:        XClientSecret,
		Env:         "X_LOGIN_CLIENT_SECRET",
		Description: "X аппын OAuth 2.0 Client Secret (confidential client).",
		Docs:        "https://developer.x.com/en/portal/dashboard",
	})
	Register(Spec{
		Name:        GitHubClientID,
		Env:         "GITHUB_LOGIN_CLIENT_ID",
		Description: "GitHub OAuth аппын Client ID. Байхгүй бол GitHub-ээр нэвтрэх товч гарахгүй.",
		Docs:        "https://github.com/settings/developers",
	})
	Register(Spec{
		Name:        GitHubClientSecret,
		Env:         "GITHUB_LOGIN_CLIENT_SECRET",
		Description: "GitHub OAuth аппын Client Secret.",
		Docs:        "https://github.com/settings/developers",
	})
	Register(Spec{
		Name: EIDRPUUID,
		Env:  "EID_RP_UUID",
		Description: "e-ID Mongolia-д бүртгүүлсэн relying party-ийн UUID. Байхгүй бол e-ID-ээр " +
			"нэвтрэх, гарын үсэг зурах унтарна.",
		Docs: "https://developer.eidmongolia.mn/dev",
	})
	Register(Spec{
		Name: EIDRPSecret,
		Env:  "EID_RP_SECRET",
		Description: "Relying party-ийн API нууц. EID_ACCOUNT_KEY тавиагүй суулгацад e-ID дансны " +
			"түлхүүр болдог тул солихоос өмнө EID_ACCOUNT_KEY-г одоогийн утгаар тавина.",
		Docs: "https://developer.eidmongolia.mn/dev",
	})
}
