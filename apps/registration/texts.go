package main

import "strings"

// What the block itself says to people who apply, by code. {n} is the value it
// is about.
var says = map[string]map[string]string{
	"mn": {
		"REQUIRED":     "Заавал бөглөнө үү.",
		"CLAIM":        "Энэ мэдээлэл нэвтрэлтээс ирдэг бөгөөд ирээгүй байна. Дахин нэвтэрч, хуваалцахыг зөвшөөрнө үү.",
		"NUMBER":       "Тоо оруулна уу.",
		"MIN":          "Хамгийн багадаа {n} байна.",
		"MAX":          "Хамгийн ихдээ {n} байна.",
		"MIN_LENGTH":   "Дор хаяж {n} тэмдэгт байна.",
		"MAX_LENGTH":   "Хамгийн ихдээ {n} тэмдэгт байна.",
		"PATTERN":      "Бичиглэл нь тохирохгүй байна.",
		"CONTAINS":     "Дотор нь {n} байх ёстой.",
		"MASK":         "{n} хэлбэртэй бичнэ үү. 9 нь цифр, A нь үсэг, * нь аль нь ч байж болно.",
		"DATE":         "Огноо оруулна уу.",
		"EARLIEST":     "{n}-оос өмнө байж болохгүй.",
		"LATEST":       "{n}-оос хойш байж болохгүй.",
		"OLDER":        "Нас нь {n} хүрсэн байх ёстой.",
		"YOUNGER":      "Нас нь {n}-оос доош байх ёстой.",
		"CHOICE":       "Жагсаалтаас сонгоно уу.",
		"EMAIL":        "И-мэйл хаяг биш байна.",
		"PHONE":        "Утасны дугаар биш байна.",
		"RULE":         "Энэ утга тохирохгүй байна.",
		"DOCUMENT":     "Баримтаа хавсаргана уу: {n}.",
		"DOCUMENT_BAD": "Баримтаа дахин хавсаргана уу: {n}.",
		"ORIGINAL":     "Эх хувийг нь үзсэнээ тэмдэглэнэ үү: {n}.",
		"FEE":          "Хураамжийг хараахан бодож чадахгүй байна: {n}.",
		"UNPAID":       "Хураамжаа төлнө үү: {n}.",
		"NO_SUBJECT":   "Таны хариултаар энэ үйлчилгээгээр бүртгүүлэх шаардлагагүй байна.",
		"NOT_CHOSEN":   "Дор хаяж нэг бүртгэл сонгоно уу.",
		"CALL":         "Одоогоор шалгаж чадсангүй, дахин оролдоно уу.",
		"NOT_FOUND":    "Мэдээлэл олдсонгүй эсвэл таарахгүй байна.",
		"INCOMPLETE":   "Дутуу зүйлээ гүйцээнэ үү.",
	},
	"en": {
		"REQUIRED":     "Fill this in.",
		"CLAIM":        "This comes from the sign-in, and it did not come. Sign in again and agree to share it.",
		"NUMBER":       "Enter a number.",
		"MIN":          "It is at least {n}.",
		"MAX":          "It is at most {n}.",
		"MIN_LENGTH":   "It has at least {n} characters.",
		"MAX_LENGTH":   "It has at most {n} characters.",
		"PATTERN":      "It is not written as it should be.",
		"CONTAINS":     "It has to have {n} in it.",
		"MASK":         "Write it like {n}: 9 is a digit, A a letter, * either.",
		"DATE":         "Enter a date.",
		"EARLIEST":     "It cannot be before {n}.",
		"LATEST":       "It cannot be after {n}.",
		"OLDER":        "The age has to be {n} or more.",
		"YOUNGER":      "The age has to be below {n}.",
		"CHOICE":       "Choose one from the list.",
		"EMAIL":        "This is not an e-mail address.",
		"PHONE":        "This is not a phone number.",
		"RULE":         "This value does not fit.",
		"DOCUMENT":     "Attach the document: {n}.",
		"DOCUMENT_BAD": "Attach the document again: {n}.",
		"ORIGINAL":     "Note that you saw the original: {n}.",
		"FEE":          "The fee cannot be worked out yet: {n}.",
		"UNPAID":       "Pay the fee: {n}.",
		"NO_SUBJECT":   "By your answers you do not have to register with this service.",
		"NOT_CHOSEN":   "Choose at least one registration.",
		"CALL":         "This could not be checked now. Try again.",
		"NOT_FOUND":    "Nothing was found, or it does not match.",
		"INCOMPLETE":   "Complete what is missing.",
	},
}

func say(lang, code, about string) string {
	all := says[lang]
	if all == nil {
		all = says["en"]
	}
	return strings.ReplaceAll(all[code], "{n}", about)
}
