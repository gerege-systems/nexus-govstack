package main

// texts are the words of the page and of the notices. The page's script reads
// the ones that start with "js" from the page itself.
var texts = map[string]map[string]string{
	"mn": {
		"other": "English", "otherLang": "en",
		"title": "Гарын үсэг зурах", "asks": "дараах зүйлд таны гарын үсгийг хүсэж байна.",
		"wrong": "Энэ холбоос буруу байна", "wrongWhy": "Гарын үсэг хүссэн үйлчилгээ энд бүртгэлгүй, эсвэл хүсэлт нь бүтэн биш байна. Үйлчилгээнийхээ хуудаснаас дахин эхлүүлнэ үү.",
		"pseudonym": "Таны нэр (псевдоним)", "hint": "Гэрчилгээгээ бүртгүүлэхдээ сонгосон нэр. Хүсэлт таны утсан дээрх eID Mongolia апп-д очно.", "send": "Утас руу илгээх",
		"code": "Баталгаажуулах код", "compare": "Утсан дээр ижил код гарч байвал л ПИН-ээ оруулна уу. Юу ч ирэхгүй бол нэрээ шалгаарай.", "again": "Дахин оролдох",
		"script":    "Энэ хуудсанд JavaScript хэрэгтэй.",
		"jsWaiting": "Утсан дээрх гарын үсгийг хүлээж байна…", "jsFinishing": "Гарын үсэгт цагийн тэмдэг авч байна…", "jsRefused": "Утсан дээрээс татгалзсан байна.",
		"jsExpired": "Хугацаа дууслаа.", "jsFailed": "Гарын үсэг зурагдсангүй. Гэрчилгээ тань хүчинтэй эсэхийг шалгаад дахин оролдоно уу.",
		"jsMany": "Хэт олон удаа оролдлоо. Арван минутын дараа дахин үзнэ үү.", "jsBroken": "Алдаа гарлаа. Дахин оролдоно уу.", "jsDone": "Үйлчилгээ рүү буцаж байна…",
		"subject":     "Цахим гарын үсэг",
		"said-signed": "Таны гарын үсэг зурагдлаа. Та зураагүй бол eID Mongolia-д нэн даруй мэдэгдэнэ үү.", "said-refused": "Та гарын үсэг зурахаас татгалзсан.",
		"said-expired": "Гарын үсэг зурах хугацаа дууссан.", "said-failed": "Гарын үсэг зурагдсангүй. Үйлчилгээнээсээ дахин эхлүүлнэ үү.",
		"certificate-signed": "Таны гэрчилгээг гарын үсэг зурахад бүртгэлээ. Та хүсээгүй бол eID Mongolia-д нэн даруй мэдэгдэнэ үү.",
		"certificate-failed": "Таны гэрчилгээг бүртгэх хүсэлт биелсэнгүй.",
	},
	"en": {
		"other": "Монгол", "otherLang": "mn",
		"title": "Sign", "asks": "asks for your signature on the following.",
		"wrong": "This link is not right", "wrongWhy": "The service that asks for a signature is not registered here, or its request is not whole. Start again from the service's page.",
		"pseudonym": "Your pseudonym", "hint": "The name you chose when you registered your certificate. The request goes to the eID Mongolia application on your phone.", "send": "Send to my phone",
		"code": "Verification code", "compare": "Type your PIN only if your phone shows the same code. If nothing comes, check the pseudonym.", "again": "Try again",
		"script":    "This page needs JavaScript.",
		"jsWaiting": "Waiting for you to sign on your phone…", "jsFinishing": "Getting a time stamp on the signature…", "jsRefused": "It was refused on the phone.",
		"jsExpired": "The time ran out.", "jsFailed": "It was not signed. Check that your certificate is valid, and try again.",
		"jsMany": "Too many tries. Try again in ten minutes.", "jsBroken": "Something went wrong. Try again.", "jsDone": "Going back to the service…",
		"subject":     "Electronic signature",
		"said-signed": "Your signature was made. If it was not you, tell eID Mongolia at once.", "said-refused": "You refused to sign.",
		"said-expired": "The time to sign ran out.", "said-failed": "The signature was not made. Start again at the service.",
		"certificate-signed": "Your certificate was registered for signing. If it was not you, tell eID Mongolia at once.",
		"certificate-failed": "Your certificate was not registered.",
	},
}
