package app

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/guiyomh/charlatan/internal/schema"
)

// Dates use fixed bounds: {date} and {pastdate} depend on the clock. The
// format applies to the bounds too.
const (
	dateGen     = "{daterange:2020-01-01,2025-12-31,yyyy-MM-dd}"
	dateTimeGen = "{daterange:2020-01-01 00:00:00,2025-12-31 23:59:59,yyyy-MM-dd HH:mm:ss}"
)

// shortValues are generators whose values have at most this many characters.
var shortValues = map[string]int{"{countryabr}": 2, "{currencyshort}": 3, "{languageabbreviation}": 3}

type guessed struct {
	value string // YAML value, already quoted; "" when nothing fits
	note  string // comment shown after the value
}

// kind is the family of a SQL type.
type kind int

const (
	kindOther kind = iota
	kindText
	kindInt
	kindDecimal
	kindBool
	kindDate
	kindDateTime
	kindTime
	kindUUID
	kindJSON
)

var (
	typeLength = regexp.MustCompile(`\((\d+)`)
	enumValues = regexp.MustCompile(`^enum\((.*)\)$`)
)

// guess picks a generator from the column name, then from its type.
func guess(c schema.Column) guessed {
	typ := strings.ToLower(strings.TrimSpace(c.Type))
	k := kindOf(typ)

	if m := enumValues.FindStringSubmatch(typ); m != nil {
		if values, ok := enumList(m[1]); ok {
			return guessed{value: quote("{randomstring:[" + strings.Join(values, ",") + "]}")}
		}
	}
	if g, ok := guessByName(strings.ToLower(c.Name), k, typ); ok {
		return g
	}

	switch k {
	case kindText:
		return textByLength(typ)
	case kindInt:
		if strings.Contains(typ, "tinyint") || strings.Contains(typ, "smallint") {
			return guessed{value: quote("{number:1,100}")}
		}

		return guessed{value: quote("{number:1,1000}")}
	case kindDecimal:
		return guessed{value: quote("{price:1,1000}")}
	case kindBool:
		return guessed{value: quote("{bool}")}
	case kindDate:
		return guessed{value: quote(dateGen)}
	case kindDateTime:
		return guessed{value: quote(dateTimeGen)}
	case kindTime:
		return guessed{value: quote("{time:HH:mm:ss}")}
	case kindUUID:
		return guessed{value: quote("{uuid}")}
	case kindJSON:
		return guessed{value: "{}", note: "JSON: describe the object here, e.g. {key: '{word}'}"}
	case kindOther:
	}

	return guessed{}
}

func kindOf(typ string) kind {
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(typ, w) {
				return true
			}
		}

		return false
	}
	switch {
	case typ == "tinyint(1)" || has("bool") || typ == "bit":
		return kindBool
	case has("json"):
		return kindJSON
	case has("uuid", "uniqueidentifier"):
		return kindUUID
	case has("timestamp", "datetime"):
		return kindDateTime
	case strings.HasPrefix(typ, "date"):
		return kindDate
	case strings.HasPrefix(typ, "time"):
		return kindTime
	case has("int"):
		return kindInt
	case has("decimal", "numeric", "money", "real", "double", "float"):
		return kindDecimal
	case has("char", "text", "clob", "string"):
		return kindText
	default:
		return kindOther
	}
}

// nameRules map column names to generators for a kind of column.
var nameRules = []struct {
	kind  kind
	match func(name string) bool
	value string
}{
	{kindText, is("email", "mail", "email_address"), "{email}"},
	{kindText, is("first_name", "firstname", "given_name"), "{firstname}"},
	{kindText, is("last_name", "lastname", "surname", "family_name"), "{lastname}"},
	{kindText, is("name", "full_name", "fullname", "display_name"), "{name}"},
	{kindText, is("username", "login", "user_name", "nickname"), "{username}"},
	{kindText, contains("phone", "mobile"), "{phone}"},
	{kindText, is("address", "street", "address_line1", "address1"), "{street}"},
	{kindText, is("city", "town"), "{city}"},
	{kindText, is("zip", "zipcode", "zip_code", "postcode", "postal_code"), "{zip}"},
	{kindText, is("state", "region"), "{state}"},
	{kindText, is("country_code"), "{countryabr}"},
	{kindText, is("country"), "{country}"},
	{kindText, is("company", "company_name", "organization"), "{company}"},
	{kindText, is("url", "website", "homepage", "link"), "{url}"},
	{kindText, is("domain"), "{domainname}"},
	{kindText, is("job_title", "position"), "{jobtitle}"},
	{kindText, is("title", "subject", "headline"), "{sentence}"},
	{kindText, is("description", "bio", "summary", "body", "content", "comment", "notes", "note"), "{paragraph}"},
	{kindText, is("password", "password_hash", "pass"), "{password}"},
	{kindText, contains("ip_address", "ipv4"), "{ipv4address}"},
	{kindText, is("ip"), "{ipv4address}"},
	{kindText, is("color", "colour"), "{hexcolor}"},
	{kindText, is("currency", "currency_code"), "{currencyshort}"},
	{kindText, is("language", "locale", "lang"), "{languageabbreviation}"},
	{kindText, is("gender"), "{gender}"},
	{kindText, is("user_agent"), "{chromeuseragent}"},
	{kindText, is("uuid", "guid"), "{uuid}"},
	{kindDecimal, is("latitude", "lat"), "{latitude}"},
	{kindDecimal, is("longitude", "lng", "lon"), "{longitude}"},
	{kindDecimal, contains("price", "amount", "total", "cost", "balance"), "{price:1,1000}"},
	{kindInt, is("age"), "{number:18,90}"},
	{kindInt, is("year"), "{number:1990,2025}"},
	{kindInt, contains("quantity", "qty", "count", "stock"), "{number:0,100}"},
}

func is(names ...string) func(string) bool {
	return func(n string) bool { return slices.Contains(names, n) }
}

func contains(parts ...string) func(string) bool {
	return func(n string) bool {
		for _, p := range parts {
			if strings.Contains(n, p) {
				return true
			}
		}

		return false
	}
}

func guessByName(name string, k kind, typ string) (guessed, bool) {
	for _, r := range nameRules {
		if r.kind == k && r.match(name) {
			// A generated text value must fit the column.
			need := shortValues[r.value]
			if need == 0 {
				need = 8
			}
			if k == kindText && tooShort(typ, need) {
				return textByLength(typ), true
			}

			return guessed{value: quote(r.value)}, true
		}
	}

	return guessed{}, false
}

// textByLength picks text that fits varchar(n) / char(n).
func textByLength(typ string) guessed {
	n := length(typ)
	switch {
	case n == 0:
		if strings.Contains(typ, "text") || strings.Contains(typ, "clob") {
			return guessed{value: quote("{sentence}")}
		}

		return guessed{value: quote("{word}")}
	case n < 8:
		return guessed{value: quote("{lexify:" + strings.Repeat("?", n) + "}")}
	case n < 40:
		return guessed{value: quote("{word}")}
	default:
		return guessed{value: quote("{sentence}")}
	}
}

func tooShort(typ string, minLength int) bool {
	n := length(typ)

	return n > 0 && n < minLength
}

func length(typ string) int {
	m := typeLength.FindStringSubmatch(typ)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}

	return n
}

// enumList parses 'a','b' into [a b]; values the generator syntax cannot carry fail.
func enumList(s string) ([]string, bool) {
	var values []string
	for part := range strings.SplitSeq(s, ",") {
		v, ok := strings.CutPrefix(strings.TrimSpace(part), "'")
		v, ok2 := strings.CutSuffix(v, "'")
		if !ok || !ok2 || v == "" || strings.ContainsAny(v, "[]{}'") {
			return nil, false
		}
		values = append(values, v)
	}

	return values, len(values) > 0
}
