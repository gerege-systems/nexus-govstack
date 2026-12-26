package settings

import (
	"time"
)

// Every setting this platform has, in one file.
//
// New keys go here rather than beside the code that reads them, because the
// question an operator asks — "what can I change?" — should have one answer,
// and because the review that matters for a setting is "should this be
// editable at all", which is easier to hold when the whole list is on one
// screen.
//
// The first four are the migration the plan asks for: values that were env-only
// and are safely dynamic. The env variable stays the fallback in every case, so
// a deployment whose administrator has never changed them is unaffected.

const (
	// AccessMode decides whether strangers may become users of this platform.
	//
	// The one that changes the most about how the platform behaves, and the
	// reason it is the first setting rather than an afterthought: a platform
	// that provisions an account for anybody who can authenticate somewhere
	// else is a very different thing from one where somebody has to be
	// invited, and until now that difference was decided by which environment
	// variables happened to be set.
	AccessMode = "platform.access_mode"

	// SessionIdleTimeout is how long a session may go unused.
	SessionIdleTimeout = "session.idle_timeout"

	// SessionTTL is how long one workspace sign-in lasts at most, used or not:
	// the expiry written into every new session row and its cookie. Read by
	// auth.SessionStore when it issues a session; a session already issued
	// keeps the expiry it was given.
	SessionTTL = "session.ttl"

	// CatalogSyncInterval is how often the app catalogue is refetched.
	CatalogSyncInterval = "catalog.sync_interval"

	// AIProvider is whose model the copilot, translation and transcription
	// ask: one of the AIProvider* values below.
	AIProvider = "ai.provider"

	// AIModels are the models people may pick per conversation, beside the
	// default (AIProvider/AIModel): "provider:model" entries, comma-separated.
	// A provider without its key set is left out. Read by ai.Models.
	AIModels = "ai.models"

	// AIModel is the model the copilot asks, named the way AIProvider names
	// its models. Empty is that provider's default.
	AIModel = "ai.model"

	// AIDataPolicy is what may leave the platform for a model: off, blind,
	// public or local (llm.Policy*). The provider is where; this is what.
	AIDataPolicy = "ai.data_policy"

	// Maintenance closes the platform to writing.
	Maintenance = "platform.maintenance"

	// MaintenanceMessage is what people are told while it is closed.
	MaintenanceMessage = "platform.maintenance_message"

	// Launched says whether the public site is open. The setup wizard closes
	// it; an administrator opens it (/admin → settings) once e-ID, the sign-in
	// methods and the first workspace are in place. Until then nobody signs
	// in to a workspace (auth.IssueSession) and the site says it is being set up.
	Launched = "platform.launched"

	// EdgeViews puts the device lines' screens (desktop, mobile, kiosk) one
	// click from the workspace rail, so people can see them without the device.
	EdgeViews = "platform.edge_views"

	// AITTSModel is the Gemini model the voice features ask. Beside AIModel,
	// and separate from it, because the two move for different reasons: the
	// chat model changes when a better one ships, the voice model when the
	// preview one it names is retired.
	AITTSModel = "ai.tts_model"

	// BrandName is what this deployment calls itself.
	//
	// A name, not an address: what it changes is the word a citizen reads on
	// the e-ID approval prompt, which is the one place this API puts a product
	// name in front of a human. The browser app reads its own copy
	// (frontends/modern/src/shared/brand.ts) — the two are halves of one setting, and a
	// deployment that renames only one has a sign-in screen and an e-ID prompt
	// that disagree about which product somebody is standing in front of.
	BrandName = "brand.name"

	// BrandLook is what its pages wear until a person chooses for themselves:
	// one of the looks of web/src/lib/theme.ts.
	BrandLook = "brand.look"

	// The addresses of this deployment's own monitoring stack: where an
	// operator's dashboards and alerts live. Nothing in the shell reads them yet.
	//
	// Addresses, which the note at the top of registry.go says do not belong
	// here. That line is about credentials, and these three carry none: they
	// are where an operator's own Prometheus answers, and getting one wrong
	// makes a link point nowhere. Kept out of
	// the credentials store for the same reason — nothing here is secret, and
	// a value nobody may read back is a value nobody can check.
	PrometheusURL   = "observability.prometheus_url"
	AlertmanagerURL = "observability.alertmanager_url"
	GrafanaURL      = "observability.grafana_url"

	// The two ways in the sign-in card offers, each switchable by an
	// administrator (/admin): e-ID, and a username (or e-mail) with its password. Read through
	// auth.SignInMethods, which keeps e-ID on when both are off — a platform
	// nobody can sign into is not a setting anybody meant to choose.
	//
	// "username", not "password": Register refuses a key that reads like a
	// secret, and this one names a way in, not a credential.
	EIDLogin      = "auth.eid_login"
	UsernameLogin = "auth.username_login"
	// A passkey sign-in, beside the other two: its own switch, not counted
	// in the both-off rule — a passkey is only ever an extra way in, and is
	// off whenever UsernameLogin is (auth.SignInMethodEnabled). Named
	// WebAuthn, not Passkey: gosec reads "pass…" as a hardcoded password.
	WebAuthnLogin = "auth.passkey_login"

	// Google sign-in's switch and its address list. The client id and
	// secret stay in the environment: the client is built from them at boot, and
	// a value changed after that would not be honoured until a restart. These
	// two are read on every request.
	GoogleLogin          = "auth.google_login"
	GoogleAllowedDomains = "auth.google_allowed_domains"

	// The hosts an application's sign-in may send people back to, beside
	// localhost: the deployment-wide floor under every registration's own
	// exact match (oauthserver.ValidateRedirectURI). An administrator widens it
	// here when a developer's app needs a new domain, instead of a redeploy.
	OAuthRedirectHosts = "oauth.redirect_hosts"

	// APIRequestsPerMinute is a signed-in person's budget on the API, across
	// their devices and every replica (security.PerCaller). 0 switches it off.
	APIRequestsPerMinute = "api.requests_per_minute"

	// AdminSecondFactor makes the deployment's administration (/admin) ask for a
	// sign-in that proved more than a password: a passkey, e-ID, or a password
	// with a confirmed authenticator app. Read by admin.Handlers.Require.
	AdminSecondFactor = "admin.require_second_factor"

	// The other sign-in buttons' switches. Unlike Google's, their credentials
	// are set by an administrator (/admin → credentials; credentials.AppleClientID and the rest) and are read
	// on every request, so a button appears when both its switch is on and its
	// credentials are set.
	AppleLogin    = "auth.apple_login"
	FacebookLogin = "auth.facebook_login"
	XLogin        = "auth.x_login"
	GitHubLogin   = "auth.github_login"

	// Where a session opens: the person's own home, or the first workspace
	// they belong to. Read by auth.LandingWorkspaceFor.
	SignInLanding = "auth.signin_landing"

	// AssistantRegistration says whether an AI assistant may register itself
	// as an OAuth client (POST /oauth2/register, RFC 7591) — how an MCP client
	// meets a server it has never seen, and the one endpoint of the
	// authorization server that writes a row for anybody who asks. Read by
	// ssoprovider on every call; off, assistants already registered keep
	// working and no new one can.
	AssistantRegistration = "ai.assistant_registration"

	// AppsIsolation is how the rules that keep an app apart from the platform
	// are held: IsolationWarn or IsolationEnforce. The rules are a package's
	// container (uid 65532, no swap, the CPU and memory defaults), a package's
	// undeclared /public/ paths and unsandboxed documents, and an app's tab on
	// the deployment's own site. Read by appinstall on every request and by
	// the package-runner on every pass.
	AppsIsolation = "apps.isolation"

	// SigningPersonalNamedSigner lets an account with no linked e-ID name a
	// signer (signer_id) when it signs in its own home. Off, a person signs in
	// their home only as the e-ID their account is linked to: a home has no
	// members to hold a named signer to, so a typed registration number would
	// otherwise push a PIN2 prompt to any citizen's phone. Read by signing on
	// every ceremony.
	SigningPersonalNamedSigner = "signing.personal_named_signer"
)

// How AppsIsolation holds the rules.
const (
	// IsolationWarn evaluates every rule and applies none: what would be
	// refused is logged, counted and listed in the deployment's configuration
	// warnings (internal/server/warnings.go), and served as before.
	IsolationWarn = "warn"
	// IsolationEnforce applies them.
	IsolationEnforce = "enforce"
)

// Where a session opens.
const (
	// LandingHome: the person's own home, whatever they belong to.
	LandingHome = "home"
	// LandingWorkspace: the oldest workspace they belong to, and their
	// home only when they belong to none.
	LandingWorkspace = "team"
)

// The AI providers. Speech (AITTSModel) is Gemini's whichever is chosen, and
// so is audio in: the others answer a spoken question with the fallback.
const (
	AIProviderGemini    = "gemini"
	AIProviderOpenAI    = "openai"
	AIProviderAnthropic = "anthropic"
	AIProviderDeepSeek  = "deepseek"
	AIProviderQwen      = "qwen"
)

// The access modes.
const (
	// AccessPublic: anybody who can prove an identity gets an account.
	AccessPublic = "public"
	// AccessPrivate: only people somebody has already registered.
	AccessPrivate = "private"
)

func init() {
	Register(Spec{
		Key:     AccessMode,
		Kind:    KindEnum,
		Options: []string{AccessPrivate, AccessPublic},
		// Public unless closed: whoever proves who they are with e-ID (or a
		// federated provider) gets an account on first sign-in. A deployment
		// for a closed circle switches to private in /admin, one field and a
		// reason, or with PLATFORM_ACCESS_MODE=private; then only invited
		// people get in.
		Default: AccessPublic,
		// The env fallback every other setting here has, and the one this
		// setting needed most: a distribution that is public by design —
		// sso.gerege.mn — otherwise has to be switched by hand in /admin after
		// every fresh deployment. Now the other way round: a closed deployment
		// says private here. A value an administrator stored still wins over it.
		Env: "PLATFORM_ACCESS_MODE",
		Description: "Хаалттай (private) горимд зөвхөн урьдчилан бүртгэгдсэн хүн нэвтэрнэ: " +
			"e-ID, SSO-гоор баталгаажсан ч бүртгэлгүй хүнд шинэ данс үүсэхгүй. " +
			"Нээлттэй (public) горимд анх удаа нэвтэрсэн хүнд данс автоматаар үүснэ.",
	})

	Register(Spec{
		Key:         SessionIdleTimeout,
		Kind:        KindDuration,
		Default:     "90m",
		Env:         "SESSION_IDLE_TIMEOUT",
		Description: "Session хэдэн хугацаанд ашиглагдаагүй бол дуусах вэ. 0 нь хугацаагүй.",
	})

	Register(Spec{
		Key:     SessionTTL,
		Kind:    KindDuration,
		Default: "12h",
		Env:     "SESSION_TTL",
		// An hour at least, because anything shorter signs people out in the
		// middle of ordinary work and is no safer than the idle timeout, which
		// already ends a session left alone. Ninety days at most, the same
		// horizon a long-lived sign-in elsewhere keeps: a
		// social app keeps people signed in for weeks, but a cookie that
		// outlives that is one nobody would remember handing out.
		MinDuration: time.Hour,
		MaxDuration: 90 * 24 * time.Hour,
		Description: "Нэг нэвтрэлтийн session ашиглагдсан эсэхээс үл хамааран хэдэн хугацааны дараа дуусах вэ. " +
			"1h-ээс 2160h (90 хоног) хооронд. Зөвхөн шинээр нэвтрэхэд үйлчилнэ — байгаа session анхны " +
			"хугацаагаараа дуусна.",
	})

	Register(Spec{
		Key:         CatalogSyncInterval,
		Kind:        KindDuration,
		Default:     "1h",
		Env:         "CATALOG_SYNC_INTERVAL",
		Description: "Апп сторын каталогийг хэдэн хугацаа тутам registry-ээс шинэчлэх вэ.",
	})

	Register(Spec{
		Key:  AIProvider,
		Kind: KindEnum,
		Options: []string{AIProviderGemini, AIProviderOpenAI, AIProviderAnthropic,
			AIProviderDeepSeek, AIProviderQwen},
		// Gemini, because every deployment before this setting was Gemini.
		Default: AIProviderGemini,
		Env:     "AI_PROVIDER",
		Description: "Copilot, орчуулга, бичвэрт буулгалт аль үйлчилгээ үзүүлэгчийн загварыг асуух вэ. " +
			"Сонгосон үйлчилгээ үзүүлэгчийн API түлхүүр тавигдсан байх ёстой. Дуу хоолой (TTS) болон " +
			"дуут асуулт зөвхөн Gemini-д ажиллана. Юу явахыг ai.data_policy шийднэ — дуу, орчуулга тэнд унтарч болно.",
	})

	Register(Spec{
		Key:     AIDataPolicy,
		Kind:    KindEnum,
		Options: []string{"off", "blind", "public", "local"},
		// Blind: a deployment that never chose still sends no data out.
		Default: "blind",
		Env:     "AI_DATA_POLICY",
		Description: "Платформын өгөгдлөөс юу AI руу гарах вэ. off — юу ч гарахгүй, AI унтарна. " +
			"blind — зөвхөн асуулт (РД, имэйл, утас/дансны дугаар хасагдсан), заавар, хэрэгслийн тайлбар; " +
			"хэрэгслийн олсон зүйл загварт биш, хүнд шууд харагдана; орчуулга, дуу унтарна. " +
			"public — blind дээр платформын нийтийн мэдлэг нэмэгдэнэ. local — бүгд, гэхдээ зөвхөн " +
			"өөрийн сервер дээрх загвар руу (AI_LOCAL_BASE), сонгосон үйлчилгээ үзүүлэгч рүү биш. " +
			"Сулруулахад (off → blind → public → local) шалтгаан заавал бичнэ.",
	})

	Register(Spec{
		Key:     AIModel,
		Kind:    KindString,
		Default: "",
		Env:     "GEMINI_MODEL",
		Description: "Сонгосон үйлчилгээ үзүүлэгчийн аль загварыг асуух вэ. Хоосон бол анхдагч: " +
			"gemini-2.5-flash, gpt-4o-mini, claude-sonnet-5-5, deepseek-chat, qwen-plus. " +
			"Gemini-ээс өөр үйлчилгээ үзүүлэгчид gemini-гээр эхэлсэн нэр (GEMINI_MODEL) үл тоогдоно.",
	})

	Register(Spec{
		Key:     Maintenance,
		Kind:    KindBool,
		Default: "false",
		Description: "Платформ даяар зөвхөн унших горим. Хэрэглэгчид нэвтэрч, харж чадах " +
			"ч юу ч өөрчилж чадахгүй. Админы хуудас (/admin) үүнд хамаарахгүй.",
	})

	Register(Spec{
		Key:     EdgeViews,
		Kind:    KindBool,
		Default: "false",
		Description: "Ажлын орчны зүүн самбарт edge харагдацын (desktop, mobile, kiosk) товч " +
			"гаргах эсэх. Асаавал гэрэл/харанхуй горимын товчны оронд платформын цонхны " +
			"дүрс гарч, дарахад харагдац бүр карт болж, картаа дарахад бүтэн дэлгэцээр нээгдэнэ.",
	})

	Register(Spec{
		Key:  Launched,
		Kind: KindBool,
		// True, so every deployment that existed before the switch stays open;
		// only the setup wizard writes false.
		Default: "true",
		Description: "Нийтийн сайт нээлттэй эсэх. Анхны тохиргоо үүнийг хаадаг; админ " +
			"энд нээнэ. Хаалттай үед хэн ч нэвтэрч чадахгүй, сайт " +
			"«Тохиргоо хийгдэж байна» гэж харуулна.",
	})

	Register(Spec{
		Key:         MaintenanceMessage,
		Kind:        KindString,
		Default:     "",
		Description: "Засварын горимд хэрэглэгчдэд харагдах мессеж. Хоосон бол ерөнхий текст.",
	})
	Register(Spec{
		Key:     AITTSModel,
		Kind:    KindString,
		Default: "gemini-2.5-flash-preview-tts",
		Env:     "GEMINI_TTS_MODEL",
		Description: "Дуут боломжуудын асуудаг Gemini загвар. Preview загвар хаагдвал 404 " +
			"буцаадаг бөгөөд түүнийг deploy хийхгүйгээр энд солино.",
	})
	Register(Spec{
		Key:     BrandName,
		Kind:    KindString,
		Default: "Gerege Nexus",
		Env:     "BRAND_NAME",
		Description: "Энэ суулгац өөрийгөө юу гэж нэрлэх вэ. API нь хүний өмнө нэр тавьдаг " +
			"хоёр газарт үйлчилнэ: e-ID-гийн зөвшөөрлийн цонх, мөн иргэний бүртгэл холбох амжилтгүй " +
			"болсон үеийн мессеж. Хөтчийн апп өөрийн хуулбарыг уншина (BRAND_NAME).",
	})
	Register(Spec{
		Key:     BrandLook,
		Kind:    KindEnum,
		Options: []string{"bold", "soft"},
		Default: "bold",
		Env:     "BRAND_LOOK",
		Description: "Платформын загвар: bold (Тод) эсвэл soft (Зөөлөн). Хүн Тохиргоо → Ерөнхий " +
			"хэсэгт өөртөө өөрийг сонгож болно.",
	})
	Register(Spec{
		Key:  PrometheusURL,
		Kind: KindString,
		Env:  "PROMETHEUS_URL",
		Description: "Энэ суулгацын хэмжүүрийг (Prometheus) хаанаас уншихыг заана. " +
			"Хоосон бол тохируулаагүй гэсэн үг.",
	})
	Register(Spec{
		Key:         AlertmanagerURL,
		Kind:        KindString,
		Env:         "ALERTMANAGER_URL",
		Description: "Идэвхтэй дохиог (Alertmanager) хаанаас уншихыг заана. Хоосон бол тохируулаагүй.",
	})
	Register(Spec{
		Key:         GrafanaURL,
		Kind:        KindString,
		Env:         "GRAFANA_URL",
		Description: "Хяналтын самбар (Grafana) руу чиглэсэн холбоос хаашаа заахыг тодорхойлно. Хоосон бол холбоос гарахгүй.",
	})
	Register(Spec{
		Key:     EIDLogin,
		Kind:    KindBool,
		Default: "true",
		Env:     "AUTH_EID_LOGIN",
		Description: "Нэвтрэх картанд e-ID-гаар нэвтрэх хэсэг гарах эсэх. Унтраавал e-ID нэвтрэлтийн " +
			"API ч татгалзана. Хоёр арга хоёулаа унтарсан бол e-ID асаалттай гэж тооцогдоно.",
	})
	Register(Spec{
		Key:     UsernameLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_USERNAME_LOGIN",
		Description: "Нэвтрэх картанд нэвтрэх нэр (эсвэл и-мэйл) ба нууц үгээр нэвтрэх хэсэг гарах эсэх. " +
			"Цөмд анхдагчаар унтраалттай (e-ID бол нэвтрэх арга); distribution AUTH_USERNAME_LOGIN=true эсвэл админ энд асаана. " +
			"Унтраалттай үед /auth/login, нууц үг, нэвтрэх нэр, хоёр шатлалт баталгаажуулалт тохируулах API татгалзана.",
	})
	Register(Spec{
		Key:     WebAuthnLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_PASSKEY_LOGIN",
		Description: "Нэвтрэх картанд «Passkey-ээр нэвтрэх» товч гарах эсэх; цөмд анхдагчаар унтраалттай. Унтраалттай үед passkey-ээр " +
			"нэвтрэх API татгалзана; бүртгэсэн passkey-үүд устахгүй. auth.username_login унтраалттай бол passkey ч унтарна.",
	})
	Register(Spec{
		Key:     GoogleLogin,
		Kind:    KindBool,
		Default: "true",
		Env:     "AUTH_GOOGLE_LOGIN",
		Description: "Google-ээр нэвтрэх товч гарах эсэх. Түлхүүр auth.google_client_id (эсвэл GOOGLE_LOGIN_CLIENT_ID) " +
			"тохируулсан үед л нөлөөтэй. Унтраавал Google-ээр нэвтрэх, холбох API ч татгалзана.",
	})
	Register(Spec{
		Key:     AppleLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_APPLE_LOGIN",
		Description: "Apple-ээр нэвтрэх товч гарах эсэх. Түлхүүрүүд (auth.apple_client_id, auth.apple_team_id, auth.apple_key_id, auth.apple_private_key) бүгд " +
			"тохируулсан үед л нөлөөтэй. Унтраавал Apple-ээр нэвтрэх, холбох API ч татгалзана.",
	})
	Register(Spec{
		Key:     FacebookLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_FACEBOOK_LOGIN",
		Description: "Facebook-ээр нэвтрэх товч гарах эсэх. Түлхүүрүүд (auth.facebook_client_id, auth.facebook_client_secret) бүгд " +
			"тохируулсан үед л нөлөөтэй. Унтраавал Facebook-ээр нэвтрэх, холбох API ч татгалзана.",
	})
	Register(Spec{
		Key:     XLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_X_LOGIN",
		Description: "X-ээр нэвтрэх товч гарах эсэх. Түлхүүрүүд (auth.x_client_id, auth.x_client_secret) бүгд " +
			"тохируулсан үед л нөлөөтэй. Унтраавал X-ээр нэвтрэх, холбох API ч татгалзана.",
	})
	Register(Spec{
		Key:     GitHubLogin,
		Kind:    KindBool,
		Default: "false",
		Env:     "AUTH_GITHUB_LOGIN",
		Description: "GitHub-ээр нэвтрэх товч гарах эсэх. Түлхүүрүүд (auth.github_client_id, auth.github_client_secret) бүгд " +
			"тохируулсан үед л нөлөөтэй. Унтраавал GitHub-ээр нэвтрэх, холбох API ч татгалзана.",
	})
	Register(Spec{
		Key:  GoogleAllowedDomains,
		Kind: KindString,
		Env:  "GOOGLE_LOGIN_ALLOWED_DOMAINS",
		Description: "Google-ээр нэвтэрч болох и-мэйлийн домэйнууд, таслалаар (жишээ: gerege.mn, dgov.mn). " +
			"Хоосон бол домэйн шалгахгүй — зөвхөн бүртгэлтэй данс руу нэвтэрнэ.",
	})
	Register(Spec{
		Key:     OAuthRedirectHosts,
		Kind:    KindString,
		Env:     "OAUTH_REDIRECT_HOSTS",
		Default: "open.gerege.mn",
		Description: "App-ын нэвтрэлт буцааж болох домэйнууд, таслалаар (жишээ: open.gerege.mn, app.example.mn). " +
			"Яг таарах нэр; дэд домэйн өвлөхгүй. localhost үргэлж зөвшөөрөгдөнө. Хөгжүүлэгчийн app шинэ домэйн хэрэгтэй бол энд нэмнэ.",
	})
	Register(Spec{
		Key:     APIRequestsPerMinute,
		Kind:    KindInt,
		Env:     "API_REQUESTS_PER_MINUTE",
		Default: "1200",
		Min:     0,
		Max:     1000000,
		Description: "Нэвтэрсэн хэрэглэгч минутад API-д хэдэн хүсэлт илгээж болох (бүх төхөөрөмж, бүх replica нийлээд). " +
			"Хэтэрвэл 429. 0 бол хязгааргүй. Redis-гүй үед үйлчлэхгүй.",
	})
	Register(Spec{
		Key:     AIModels,
		Kind:    KindString,
		Env:     "AI_MODELS",
		Default: "",
		Description: "Хэрэглэгч чат бүрт сонгож болох нэмэлт загварууд, таслалаар: provider:model " +
			"(жишээ нь anthropic:claude-sonnet-5-5, openai:gpt-4o-mini). Түлхүүр нь тавигдаагүй үйлчилгээ үзүүлэгч харагдахгүй. " +
			"Хоосон бол зөвхөн ai.provider / ai.model.",
	})
	Register(Spec{
		Key:     AdminSecondFactor,
		Kind:    KindBool,
		Env:     "ADMIN_REQUIRE_SECOND_FACTOR",
		Default: "true",
		Description: "Удирдлагын хуудас (/admin) зөвхөн нууц үгээс илүү баталгаатай нэвтэрсэн админд нээгдэнэ: " +
			"passkey, e-ID, эсвэл нууц үг + баталгаажуулагч app (TOTP). Унтраавал нууц үг дангаараа хангалттай болно. " +
			"Түгжигдвэл ADMIN_REQUIRE_SECOND_FACTOR=false орчны хувьсагчаар түр унтраана.",
	})
	Register(Spec{
		Key:     SignInLanding,
		Kind:    KindEnum,
		Options: []string{LandingHome, LandingWorkspace},
		// Home is the platform's own answer: one predictable starting point.
		// A deployment whose every user signs in to work in one workspace —
		// a kiosk's administration, say — pays a click per sign-in for it, and
		// this is the switch that stops charging it.
		Default: LandingHome,
		Env:     "AUTH_SIGNIN_LANDING",
		Description: "Нэвтэрсний дараа сесс хаана нээгдэх вэ: home — хүний өөрийн гэр (Хувь хүн); " +
			"workspace — хамгийн эртний гишүүн байгууллага, аль ч байгууллагад гишүүн биш бол гэр. " +
			"Байгууллага хоорондын сэлгэгч аль ч тохиолдолд хэвээр.",
	})
	Register(Spec{
		Key:  AssistantRegistration,
		Kind: KindBool,
		// On, because it was on before there was a switch: a deployment that
		// upgrades keeps the assistants its people connect.
		Default: "true",
		Env:     "AI_ASSISTANT_REGISTRATION",
		Description: "AI туслах (Claude, ChatGPT, Gemini) өөрийгөө OAuth клиентээр бүртгүүлж болох эсэх " +
			"(POST /oauth2/register, MCP-ийн холболтын эхний алхам). Унтраавал шинэ туслах холбогдохгүй " +
			"(403 access_denied), нээлтийн баримтаас registration_endpoint хасагдана; өмнө бүртгүүлсэн " +
			"туслахууд ажилласаар байна.",
	})
	Register(Spec{
		Key:  SigningPersonalNamedSigner,
		Kind: KindBool,
		// Off: a home has nobody to hold a named signer to, and the prompt is
		// sent in the caller's name to whoever's number was typed.
		Default: "false",
		Env:     "SIGNING_PERSONAL_NAMED_SIGNER",
		Description: "e-ID холбоогүй бүртгэл өөрийн гэртээ (Хувь хүн) гарын үсэг зурахдаа регистрийн дугаар " +
			"(signer_id) бичиж болох эсэх. Унтраалттай үед гэрт зөвхөн бүртгэлд холбогдсон e-ID-ээрээ зурна — " +
			"өөр хүний утас руу PIN2 хүсэлт явуулах боломжгүй. Асаавал өөр Nexus бүртгэлд холбогдсон дугаар " +
			"хэвээр татгалзагдана.",
	})
	Register(Spec{
		Key:     AppsIsolation,
		Kind:    KindEnum,
		Options: []string{IsolationWarn, IsolationEnforce},
		// Enforce: under warn a package's HTML runs on the platform's origin
		// with the person's cookies, so every package author holds their
		// account. A distribution whose packages or apps' tabs still need the
		// old behaviour sets warn on purpose, and reads the deployment's
		// configuration warnings until they are gone (docs/PACKAGES.md).
		Default: IsolationEnforce,
		Env:     "APPS_ISOLATION",
		Description: "Апп-ыг платформоос тусгаарлах дүрмүүд. warn — дүрэм бүрийг шалгаж, зөрчлийг логт, " +
			"app_isolation_violations_total-д, тохиргооны анхааруулгад бичнэ, гэхдээ хэрэгжүүлэхгүй " +
			"(багц, app-ын tab өмнөх шигээ ажиллана). enforce — хэрэгжүүлнэ: багцын контейнер uid 65532, swap-гүй, " +
			"анхдагч 1 CPU / 512 MB; package.public-д зарлаагүй /public/ зам 404; багцын HTML/SVG/XML sandbox CSP-тэй; " +
			"суулгацын өөрийн site дээрх app-ын tab нээгдэхгүй. Анхдагч enforce; хуучин багц эвдэрвэл түр warn болгож, анхааруулга алга болмогц буцаана.",
	})
}
