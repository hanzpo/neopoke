package recipes

// Where a posting is: Hanz wants roles in the US and Canada only. Boards write locations
// every way ("Seattle, WA", "US-CA-Menlo Park", "Israel, Tel Aviv", "Berlin, Berlin, DEU",
// "2 Locations", "In-Office"), so each part of a location is sorted by its strongest
// marker: a North American country, state, province or city beats a foreign one, and a
// foreign one beats a bare two-letter code ("Tel Aviv, IL" is Israel, not Illinois). A
// posting is dropped only when nothing in it points to North America and something
// points elsewhere; a location that says nothing ("Remote", "2 Locations") falls back
// to the title, and then to keeping it.

import (
	"regexp"
	"strings"
)

func wordsRe(caseSensitive bool, words ...string) *regexp.Regexp {
	flags := `(?i)`
	if caseSensitive {
		flags = ``
	}
	return regexp.MustCompile(flags + `(?:^|[^\pL])(?:` + strings.Join(words, "|") + `)(?:[^\pL]|$)`)
}

var (
	naStrongRe = wordsRe(false,
		`united\s+states`, `usa`, `u\.s\.a?\.?`, `north\s+america`, `canada`,
		// states and provinces whose names are not also foreign places
		`alabama`, `alaska`, `arizona`, `arkansas`, `california`, `colorado`, `connecticut`, `delaware`, `florida`,
		`hawaii`, `idaho`, `illinois`, `indiana`, `iowa`, `kansas`, `kentucky`, `louisiana`, `maine`, `maryland`,
		`massachusetts`, `michigan`, `minnesota`, `mississippi`, `missouri`, `montana`, `nebraska`, `nevada`,
		`new\s+hampshire`, `new\s+jersey`, `new\s+mexico`, `new\s+york`, `north\s+carolina`, `north\s+dakota`, `ohio`,
		`oklahoma`, `oregon`, `pennsylvania`, `rhode\s+island`, `south\s+carolina`, `south\s+dakota`, `tennessee`,
		`texas`, `utah`, `vermont`, `virginia`, `washington`, `wisconsin`, `wyoming`,
		`ontario`, `british\s+columbia`, `qu[eé]bec`, `alberta`, `manitoba`, `saskatchewan`, `nova\s+scotia`,
		`new\s+brunswick`, `newfoundland`,
		// cities that postings name alone
		`nyc`, `sf`, `bay\s+area`, `silicon\s+valley`, `san\s+francisco`, `seattle`, `chicago`, `boston`, `austin`,
		`los\s+angeles`, `menlo\s+park`, `mountain\s+view`, `palo\s+alto`, `sunnyvale`, `san\s+jose`, `santa\s+clara`,
		`cupertino`, `san\s+mateo`, `foster\s+city`, `redwood\s+city`, `redmond`, `bellevue`, `kirkland`, `san\s+diego`,
		`santa\s+monica`, `irvine`, `costa\s+mesa`, `santa\s+ana`, `el\s+segundo`, `hawthorne`, `los\s+gatos`, `fremont`,
		`miami`, `denver`, `boulder`, `atlanta`, `dallas`, `houston`, `philadelphia`, `bala\s+cynwyd`, `pittsburgh`,
		`jersey\s+city`, `princeton`, `stamford`, `greenwich`, `phoenix`, `salt\s+lake`, `lehi`, `portland`,
		`minneapolis`, `detroit`, `ann\s+arbor`, `nashville`, `raleigh`, `durham`, `arlington`, `reston`,
		`toronto`, `waterloo`, `kitchener`, `vancouver`, `montr[eé]al`, `ottawa`, `kanata`, `calgary`, `edmonton`,
		`mississauga`, `markham`, `winnipeg`, `halifax`,
	)
	naStrongCaseRe = wordsRe(true, `US`, `USA`, `CAN`, `LA`, `D\.?C\.?`)
	foreignRe      = wordsRe(false,
		`uk`, `united\s+kingdom`, `england`, `scotland`, `wales`, `ireland`, `dublin`, `cork`, `london`, `edinburgh`, `glasgow`,
		`bristol`, `belfast`, `oxford`, `europe`, `emea`, `apac`, `latam`, `asia`, `international`,
		`netherlands`, `amsterdam`, `germany`, `berlin`, `munich`, `m[uü]nchen`, `hamburg`, `frankfurt`, `france`,
		`paris`, `grenoble`, `switzerland`, `z[uü]rich`, `zug`, `baar`, `geneva`, `basel`, `lausanne`, `austria`,
		`vienna`, `belgium`, `brussels`, `luxembourg`, `denmark`, `copenhagen`, `aarhus`, `sweden`, `stockholm`,
		`norway`, `oslo`, `finland`, `helsinki`, `spain`, `madrid`, `barcelona`, `portugal`, `lisbon`, `italy`,
		`milan`, `rome`, `poland`, `warsaw`, `warszawa`, `krak[oó]w`, `gda[nń]sk`, `wroc[lł]aw`, `czech\w*`,
		`prague`, `romania`, `bucharest`, `hungary`, `budapest`, `serbia`, `belgrade`, `greece`, `athens`,
		`cyprus`, `limassol`, `malta`, `estonia`, `tallinn`, `lithuania`, `vilnius`, `latvia`, `ukraine`, `kyiv`,
		`turkey`, `istanbul`, `israel`, `tel\s+aviv`, `herzliya`, `haifa`, `jerusalem`, `uae`,
		`united\s+arab\s+emirates`, `dubai`, `abu\s+dhabi`, `saudi`, `riyadh`, `qatar`, `doha`, `egypt`, `cairo`,
		`south\s+africa`, `cape\s+town`, `johannesburg`, `nigeria`, `lagos`, `kenya`, `nairobi`, `india`,
		`bangalore`, `bengaluru`, `hyderabad`, `pune`, `mumbai`, `delhi`, `gurgaon`, `gurugram`, `noida`, `chennai`,
		`singapore`, `hong\s+kong`, `china`, `shanghai`, `beijing`, `shenzhen`, `hangzhou`, `taiwan`, `taipei`,
		`hsinchu`, `japan`, `tokyo`, `osaka`, `korea`, `seoul`, `australia`, `sydney`, `melbourne`, `new\s+zealand`,
		`auckland`, `philippines`, `manila`, `vietnam`, `indonesia`, `jakarta`, `malaysia`, `kuala\s+lumpur`,
		`thailand`, `bangkok`, `brazil`, `s[aã]o\s+paulo`, `mexico`, `guadalajara`, `argentina`, `buenos\s+aires`,
		`chile`, `santiago`, `colombia`, `bogot[aá]`, `costa\s+rica`, `peru`, `pakistan`, `bangladesh`, `sri\s+lanka`,
	)
	// ISO country codes as boards write them ("London, England, GBR", "Zurich, CH").
	foreignCaseRe = wordsRe(true,
		`GBR`, `DEU`, `NLD`, `FRA`, `ESP`, `ITA`, `IRL`, `CHE`, `POL`, `ISR`, `IND`, `CHN`, `JPN`, `KOR`, `SGP`, `HKG`,
		`TWN`, `AUS`, `BRA`, `MEX`, `ZAF`, `ARE`, `ROU`, `CZE`, `LUX`, `CRI`,
		`GB`, `IE`, `CH`, `DE`, `FR`, `NL`, `ES`, `IT`, `PL`, `IL`, `IN`, `CN`, `JP`, `KR`, `SG`, `HK`, `TW`, `AU`, `BR`, `MX`,
	)
	// Bare state and province codes. DE, IL, IN and the like are left out: they are
	// also country codes, and the states' postings name a city anyway.
	naWeakRe = wordsRe(true,
		`AL`, `AK`, `AZ`, `AR`, `CA`, `CO`, `CT`, `FL`, `GA`, `HI`, `IA`, `KS`, `KY`, `MA`, `MD`, `ME`, `MI`, `MN`, `MO`,
		`MS`, `MT`, `NC`, `ND`, `NE`, `NH`, `NJ`, `NM`, `NV`, `NY`, `OH`, `OK`, `OR`, `PA`, `RI`, `SC`, `SD`, `TN`, `TX`,
		`UT`, `VA`, `VT`, `WA`, `WI`, `WV`, `WY`, `ON`, `BC`, `QC`, `AB`, `MB`, `NS`,
	)
	locationSplitRe = regexp.MustCompile(`;|\||\n|/| or `)
)

type place int

const (
	placeUnknown place = iota
	placeForeign
	placeNA
)

func classify(s string, codes bool) place {
	switch {
	case naStrongRe.MatchString(s) || naStrongCaseRe.MatchString(s):
		return placeNA
	case foreignRe.MatchString(s) || codes && foreignCaseRe.MatchString(s):
		return placeForeign
	case codes && naWeakRe.MatchString(s):
		return placeNA
	}
	return placeUnknown
}

// LocationWanted: is the posting in the US or Canada, or does nothing say it is not?
func LocationWanted(location, title string) bool {
	foreign := false
	for _, part := range locationSplitRe.Split(location, -1) {
		switch classify(part, true) {
		case placeNA:
			return true
		case placeForeign:
			foreign = true
		}
	}
	if foreign {
		return false
	}
	// Titles are full of short capitalised words ("AI", "ML", "IT"), so codes do not count there.
	return classify(title, false) != placeForeign
}
