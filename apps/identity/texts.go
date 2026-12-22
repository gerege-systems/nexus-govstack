package main

// texts are the sign-in page's words. The page's script reads the ones that
// start with "js" from the page itself.
var texts = map[string]map[string]string{
	"mn": {
		"title": "Нэвтрэх", "to": "үйлчилгээнд нэвтрэх",
		"wrong": "Энэ холбоос буруу байна", "wrongWhy": "Нэвтрэх гэж байсан үйлчилгээ энд бүртгэлгүй, эсвэл буцах хаяг нь зөрж байна. Үйлчилгээнийхээ хуудаснаас дахин эхлүүлнэ үү.",
		"scan": "QR код уншуулах", "scanHow": "Утасны eID Mongolia апп-аараа кодыг уншуулна уу.",
		"push": "Иргэний дугаараар", "number": "Иргэний бүртгэлийн дугаар эсвэл виртуал дугаар", "send": "Утас руу илгээх",
		"wallet": "Өөр хэтэвч апп-аар", "code": "Баталгаажуулах код", "compare": "Утсан дээр ижил код гарч байвал л зөвшөөрнө үү.",
		"consent": "Мэдээллээ өгөх үү?", "gets": "дараах мэдээллийг авахыг хүсэж байна.", "must": "заавал", "nothing": "Үйлчилгээнд зөвхөн таныг таних дугаар очно.",
		"signs":     "Таны нэрээр гарын үсэг хүсэх боломжтой болно. Гарын үсэг бүрийг та утсан дээрээ ПИН-ээрээ зурна.",
		"registers": "Бүртгэлүүд дэх таны өөрийн бичлэгийг, хэн харсныг нь таны нэрээр авч үзэх боломжтой болно.",
		"yes":       "Зөвшөөрөх", "no": "Татгалзах", "again": "Дахин оролдох", "script": "Энэ хуудсанд JavaScript хэрэгтэй.",
		"jsWaiting": "Утсан дээрх хариуг хүлээж байна…", "jsRefused": "Утсан дээрээс татгалзсан байна.", "jsExpired": "Хугацаа дууслаа.",
		"jsOver": "Нэвтрэх хугацаа дууссан. Үйлчилгээнийхээ хуудаснаас дахин эхлүүлнэ үү.", "jsMany": "Хэт олон удаа оролдлоо. Арван минутын дараа дахин үзнэ үү.",
		"jsBroken": "Алдаа гарлаа. Дахин оролдоно уу.", "jsDone": "Үйлчилгээ рүү буцаж байна…",
		"name": "Бүтэн нэр", "given_name": "Нэр", "family_name": "Эцэг, эхийн нэр", "middle_name": "Дунд нэр", "preferred_username": "Хэрэглэгчийн нэр",
		"nickname": "Хоч", "gender": "Хүйс", "birthdate": "Төрсөн огноо", "email": "Имэйл", "email_verified": "Имэйл баталгаажсан эсэх",
		"phone_number": "Утасны дугаар", "phone_number_verified": "Утас баталгаажсан эсэх", "picture": "Зураг", "address": "Хаяг", "locale": "Хэл", "zoneinfo": "Цагийн бүс",
	},
	"en": {
		"title": "Sign in", "to": "sign in to this service",
		"wrong": "This link is not right", "wrongWhy": "The service you came from is not registered here, or its return address is a different one. Start again from the service's page.",
		"scan": "Scan a QR code", "scanHow": "Scan the code with the eID Mongolia application on your phone.",
		"push": "With your number", "number": "Civil registration number or virtual id", "send": "Send to my phone",
		"wallet": "With another wallet", "code": "Verification code", "compare": "Approve only if your phone shows the same code.",
		"consent": "Share your data?", "gets": "asks for the following about you.", "must": "required", "nothing": "The service gets only an identifier that stands for you.",
		"signs":     "It will be able to ask for your signature. You make each signature yourself, on your phone, with your PIN.",
		"registers": "It will be able to read your own records in the registries, and who has looked at them, on your behalf.",
		"yes":       "Agree", "no": "Refuse", "again": "Try again", "script": "This page needs JavaScript.",
		"jsWaiting": "Waiting for your phone…", "jsRefused": "It was refused on the phone.", "jsExpired": "The time ran out.",
		"jsOver": "The sign-in is over. Start again from the service's page.", "jsMany": "Too many tries. Try again in ten minutes.",
		"jsBroken": "Something went wrong. Try again.", "jsDone": "Going back to the service…",
		"name": "Full name", "given_name": "Given name", "family_name": "Family name", "middle_name": "Middle name", "preferred_username": "User name",
		"nickname": "Nickname", "gender": "Gender", "birthdate": "Date of birth", "email": "Email", "email_verified": "Whether the email is verified",
		"phone_number": "Phone number", "phone_number_verified": "Whether the phone is verified", "picture": "Picture", "address": "Address", "locale": "Language", "zoneinfo": "Time zone",
	},
}
