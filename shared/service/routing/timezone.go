package routing

// tzForCountry maps an ISO-3166 alpha-2 country code to a representative IANA time zone — a first
// approximation of a visitor's local time derived from the geo-IP country we already resolve.
//
// For a country that spans several zones (US, RU, CA, AU, BR, …) this is its most-populous zone, so
// it is deliberately approximate: it cannot distinguish New York from Los Angeles from a country-level
// lookup. An exact per-visitor zone would need the GeoLite2-City database (its Location.TimeZone);
// until then, rules that need precision should name the zone explicitly, e.g. now.getHours("Europe/Berlin").
//
// An unmapped country returns "", which the CEL timestamp methods treat as UTC — so now.getHours(tz)
// never errors, it just falls back to UTC when we can't place the visitor.
var countryTZ = map[string]string{
	// North America
	"US": "America/New_York", "CA": "America/Toronto", "MX": "America/Mexico_City",
	// Central & South America
	"BR": "America/Sao_Paulo", "AR": "America/Argentina/Buenos_Aires", "CL": "America/Santiago",
	"CO": "America/Bogota", "PE": "America/Lima", "VE": "America/Caracas", "EC": "America/Guayaquil",
	"CR": "America/Costa_Rica", "PA": "America/Panama", "GT": "America/Guatemala", "UY": "America/Montevideo",
	// Europe
	"GB": "Europe/London", "IE": "Europe/Dublin", "FR": "Europe/Paris", "DE": "Europe/Berlin",
	"ES": "Europe/Madrid", "PT": "Europe/Lisbon", "IT": "Europe/Rome", "NL": "Europe/Amsterdam",
	"BE": "Europe/Brussels", "LU": "Europe/Luxembourg", "CH": "Europe/Zurich", "AT": "Europe/Vienna",
	"SE": "Europe/Stockholm", "NO": "Europe/Oslo", "DK": "Europe/Copenhagen", "FI": "Europe/Helsinki",
	"IS": "Atlantic/Reykjavik", "PL": "Europe/Warsaw", "CZ": "Europe/Prague", "SK": "Europe/Bratislava",
	"HU": "Europe/Budapest", "RO": "Europe/Bucharest", "BG": "Europe/Sofia", "GR": "Europe/Athens",
	"HR": "Europe/Zagreb", "RS": "Europe/Belgrade", "SI": "Europe/Ljubljana", "UA": "Europe/Kyiv",
	"RU": "Europe/Moscow", "TR": "Europe/Istanbul", "EE": "Europe/Tallinn", "LV": "Europe/Riga",
	"LT": "Europe/Vilnius",
	// Middle East & Africa
	"IL": "Asia/Jerusalem", "SA": "Asia/Riyadh", "AE": "Asia/Dubai", "QA": "Asia/Qatar",
	"KW": "Asia/Kuwait", "JO": "Asia/Amman", "LB": "Asia/Beirut", "IQ": "Asia/Baghdad",
	"IR": "Asia/Tehran", "ZA": "Africa/Johannesburg", "NG": "Africa/Lagos", "EG": "Africa/Cairo",
	"KE": "Africa/Nairobi", "MA": "Africa/Casablanca", "TN": "Africa/Tunis", "DZ": "Africa/Algiers",
	"GH": "Africa/Accra", "ET": "Africa/Addis_Ababa",
	// Asia & Oceania
	"IN": "Asia/Kolkata", "PK": "Asia/Karachi", "BD": "Asia/Dhaka", "LK": "Asia/Colombo",
	"CN": "Asia/Shanghai", "HK": "Asia/Hong_Kong", "TW": "Asia/Taipei", "JP": "Asia/Tokyo",
	"KR": "Asia/Seoul", "SG": "Asia/Singapore", "MY": "Asia/Kuala_Lumpur", "ID": "Asia/Jakarta",
	"TH": "Asia/Bangkok", "VN": "Asia/Ho_Chi_Minh", "PH": "Asia/Manila", "KH": "Asia/Phnom_Penh",
	"AU": "Australia/Sydney", "NZ": "Pacific/Auckland",
}

// tzForCountry returns the representative IANA zone for an ISO-2 country code ("" if unknown).
func tzForCountry(iso2 string) string {
	return countryTZ[iso2]
}
