package process

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"testing"
)

// TestFeedbackScopesG0NativeSandbox checks authored scope keys in the native sandbox.
func TestFeedbackScopesG0NativeSandbox(t *testing.T) {
	p := sandboxPython(t)
	common, err := os.ReadFile("artifacts/feedback-common.py")
	if err != nil {
		t.Fatal(err)
	}
	scopes, err := os.ReadFile("artifacts/feedback-scopes.py")
	if err != nil {
		t.Fatal(err)
	}
	source := string(common) + "\n" + string(scopes) + "\ndef execute(c): return {'mode':'result','value':scope_chain(c.customer,c.job,c.reference)}\n"
	var production map[string]any
	if err := json.Unmarshal([]byte(feedbackScopePublicSeed), &production); err != nil {
		t.Fatal(err)
	}
	fixture := map[string]any{"stateAliases": map[string]any{"by": "bayern"}, "areas": []any{
		map[string]any{"id": "augsburg", "latitude": 48.3705, "longitude": 10.8978, "radiusKm": 30},
		map[string]any{"id": "koeln", "latitude": 50.9375, "longitude": 6.9603, "radiusKm": 30},
	}}
	base := map[string]any{"mgoCategory": 17, "expertise": 1, "country": "DE", "state": "Bayern", "city": "Gersthofen", "latitude": 48.4240, "longitude": 10.8730}
	c := "Insight Customer 90001"
	k := c + " | Job category 17"
	e := k + " | Expertise 1"
	city := " | City de / bayern / gersthofen"
	area := " | Area augsburg"
	state := " | Region de / bayern"
	nine := []string{e + city, e + area, e + state, e, k + city, k + area, k + state, k, c}
	type testCase struct {
		name      string
		changes   map[string]any
		reference map[string]any
		want      []string
	}
	cases := []testCase{
		{"exact-nine", nil, fixture, nine},
		{"alias-BY", map[string]any{"state": "BY"}, fixture, nine},
		{"expertise-zero", map[string]any{"expertise": 0}, fixture, nine[4:]},
		{"expertise-missing", map[string]any{"expertise": nil}, fixture, nine[4:]},
		{"category-unknown", map[string]any{"mgoCategory": -1}, fixture, []string{c}},
		{"category-missing", map[string]any{"mgoCategory": nil}, fixture, []string{c}},
		{"no-coordinates", map[string]any{"latitude": nil, "longitude": nil}, fixture, []string{e + city, e + state, e, k + city, k + state, k, c}},
		{"partial-coordinates", map[string]any{"longitude": nil}, fixture, []string{e + city, e + state, e, k + city, k + state, k, c}},
		{"no-city", map[string]any{"city": ""}, fixture, []string{e + area, e + state, e, k + area, k + state, k, c}},
		{"no-state", map[string]any{"state": ""}, fixture, []string{e + area, e, k + area, k, c}},
		{"no-country", map[string]any{"country": ""}, fixture, []string{e + area, e, k + area, k, c}},
		{"outside-radii-state-fallback", map[string]any{"latitude": 0, "longitude": 0}, fixture, []string{e + city, e + state, e, k + city, k + state, k, c}},
		{"production-augsburg", nil, production, nine},
	}
	nrw := " | Region de / nordrhein-westfalen"
	koeln := " | City de / nordrhein-westfalen / köln"
	cases = append(cases, testCase{"production-koeln-alias-nfc", map[string]any{"state": "North Rhine-Westphalia", "city": " Ko\u0308ln ", "latitude": 50.9375, "longitude": 6.9603}, production, []string{e + koeln, e + " | Area koeln", e + nrw, e, k + koeln, k + " | Area koeln", k + nrw, k, c}})
	bw := " | Region de / baden-württemberg"
	stuttgart := " | City de / baden-württemberg / stuttgart"
	cases = append(cases, testCase{"production-state-umlaut", map[string]any{"state": "BW", "city": "Stuttgart", "latitude": nil}, production, []string{e + stuttgart, e + bw, e, k + stuttgart, k + bw, k, c}})
	boundary := 30.0 / 6371.0088 * 180 / math.Pi
	for _, d := range []struct {
		name    string
		lon     float64
		include bool
	}{
		{"radius-inside", boundary - 1e-8, true}, {"radius-boundary", boundary, true}, {"radius-outside", boundary + 1e-8, false},
	} {
		ref := map[string]any{"areas": []any{map[string]any{"id": "boundary", "latitude": 0, "longitude": 0, "radiusKm": 30}}}
		want := []string{e + city, e + state, e, k + city, k + state, k, c}
		if d.include {
			want = []string{e + city, e + " | Area boundary", e + state, e, k + city, k + " | Area boundary", k + state, k, c}
		}
		cases = append(cases, testCase{d.name, map[string]any{"latitude": 0, "longitude": d.lon}, ref, want})
	}
	for _, reverse := range []bool{false, true} {
		areas := []any{map[string]any{"id": "zeta", "latitude": 0, "longitude": -0.1, "radiusKm": 30}, map[string]any{"id": "alpha", "latitude": 0, "longitude": 0.1, "radiusKm": 30}}
		name := "tie-lexical"
		if reverse {
			areas[0], areas[1] = areas[1], areas[0]
			name = "tie-reversed"
		}
		cases = append(cases, testCase{name, map[string]any{"latitude": 0, "longitude": 0}, map[string]any{"areas": areas}, []string{e + city, e + " | Area alpha", e + state, e, k + city, k + " | Area alpha", k + state, k, c}})
	}
	cases = append(cases, testCase{"closest-before-lexical", map[string]any{"latitude": 0, "longitude": -0.09}, map[string]any{"areas": []any{map[string]any{"id": "alpha", "latitude": 0, "longitude": 0.1, "radiusKm": 30}, map[string]any{"id": "zeta", "latitude": 0, "longitude": -0.1, "radiusKm": 30}}}, []string{e + city, e + " | Area zeta", e + state, e, k + city, k + " | Area zeta", k + state, k, c}})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := map[string]any{}
			for key, value := range base {
				job[key] = value
			}
			for key, value := range tc.changes {
				job[key] = value
			}
			reply, err := p.script(context.Background(), source, "execute", map[string]any{"customer": 90001, "job": job, "reference": tc.reference})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(reply.Result["value"])
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			if err = json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("chain\ngot  %q\nwant %q", got, tc.want)
			}
		})
	}
	guardSource := string(common) + "\n" + string(scopes) + `
def execute(c):
    try:
        nearest_area({'latitude':float(c.latitude),'longitude':float(c.longitude)}, {'areas':[]})
    except ValueError as ex:
        return {'mode':'result','value': str(ex) == 'invalid job coordinates'}
    return {'mode':'result','value':False}
`
	for _, coordinates := range []struct{ name, latitude, longitude string }{
		{"invalid-latitude-nan", "nan", "0"},
		{"invalid-latitude-positive-infinity", "inf", "0"},
		{"invalid-latitude-negative-infinity", "-inf", "0"},
		{"invalid-latitude-above-range", "90.1", "0"},
		{"invalid-latitude-below-range", "-90.1", "0"},
		{"invalid-longitude-above-range", "0", "180.1"},
		{"invalid-longitude-below-range", "0", "-180.1"},
	} {
		t.Run(coordinates.name, func(t *testing.T) {
			reply, err := p.script(context.Background(), guardSource, "execute", map[string]any{"latitude": coordinates.latitude, "longitude": coordinates.longitude})
			if err != nil {
				t.Fatal(err)
			}
			if reply.Result["value"] != true {
				t.Fatalf("invalid coordinate guard not observed: %+v", reply.Result)
			}
		})
	}

}

const feedbackScopePublicSeed = `{"referenceVersion":"de-gv-isys-2025-12-31-centres-2024-12-31-slugpolicy-v1","populationDate":"2025-12-31","territoryDate":"2025-12-31","coordinateAssignmentDate":"2024-12-31","coordinateReferenceSystem":"WGS84","coordinateMeaning":"BKG DLM250 named settlement point","minimumPopulation":200000,"areas":[{"id":"aachen","cityKey":"aachen","label":"Aachen","officialName":"Aachen, Stadt","ags":"05334002","state":"nordrhein-westfalen","population":263703,"latitude":50.773516,"longitude":6.0848,"radiusKm":30},{"id":"augsburg","cityKey":"augsburg","label":"Augsburg","officialName":"Augsburg","ags":"09761000","state":"bayern","population":301786,"latitude":48.368384,"longitude":10.897594,"radiusKm":30},{"id":"berlin","cityKey":"berlin","label":"Berlin","officialName":"Berlin, Stadt","ags":"11000000","state":"berlin","population":3700577,"latitude":52.51767,"longitude":13.405538,"radiusKm":30},{"id":"bielefeld","cityKey":"bielefeld","label":"Bielefeld","officialName":"Bielefeld, Stadt","ags":"05711000","state":"nordrhein-westfalen","population":331419,"latitude":52.021995,"longitude":8.534049,"radiusKm":30},{"id":"bochum","cityKey":"bochum","label":"Bochum","officialName":"Bochum, Stadt","ags":"05911000","state":"nordrhein-westfalen","population":358880,"latitude":51.482699,"longitude":7.217177,"radiusKm":30},{"id":"bonn","cityKey":"bonn","label":"Bonn","officialName":"Bonn, Stadt","ags":"05314000","state":"nordrhein-westfalen","population":323587,"latitude":50.734245,"longitude":7.099187,"radiusKm":30},{"id":"braunschweig","cityKey":"braunschweig","label":"Braunschweig","officialName":"Braunschweig, Stadt","ags":"03101000","state":"niedersachsen","population":252811,"latitude":52.26249,"longitude":10.520525,"radiusKm":30},{"id":"bremen","cityKey":"bremen","label":"Bremen","officialName":"Bremen, Stadt","ags":"04011000","state":"bremen","population":588413,"latitude":53.075606,"longitude":8.809338,"radiusKm":30},{"id":"chemnitz","cityKey":"chemnitz","label":"Chemnitz","officialName":"Chemnitz, Stadt","ags":"14511000","state":"sachsen","population":247252,"latitude":50.833593,"longitude":12.921602,"radiusKm":30},{"id":"dortmund","cityKey":"dortmund","label":"Dortmund","officialName":"Dortmund, Stadt","ags":"05913000","state":"nordrhein-westfalen","population":600880,"latitude":51.514171,"longitude":7.464165,"radiusKm":30},{"id":"dresden","cityKey":"dresden","label":"Dresden","officialName":"Dresden, Stadt","ags":"14612000","state":"sachsen","population":562764,"latitude":51.051697,"longitude":13.736883,"radiusKm":30},{"id":"duisburg","cityKey":"duisburg","label":"Duisburg","officialName":"Duisburg, Stadt","ags":"05112000","state":"nordrhein-westfalen","population":500810,"latitude":51.433259,"longitude":6.765477,"radiusKm":30},{"id":"duesseldorf","cityKey":"düsseldorf","label":"Düsseldorf","officialName":"Düsseldorf, Stadt","ags":"05111000","state":"nordrhein-westfalen","population":619444,"latitude":51.22422,"longitude":6.780068,"radiusKm":30},{"id":"erfurt","cityKey":"erfurt","label":"Erfurt","officialName":"Erfurt, Stadt","ags":"16051000","state":"thüringen","population":217159,"latitude":50.977122,"longitude":11.027236,"radiusKm":30},{"id":"essen","cityKey":"essen","label":"Essen","officialName":"Essen, Stadt","ags":"05113000","state":"nordrhein-westfalen","population":573618,"latitude":51.455843,"longitude":7.012583,"radiusKm":30},{"id":"frankfurt-am-main","cityKey":"frankfurt am main","label":"Frankfurt am Main","officialName":"Frankfurt am Main, Stadt","ags":"06412000","state":"hessen","population":760656,"latitude":50.11088,"longitude":8.682433,"radiusKm":30},{"id":"freiburg-im-breisgau","cityKey":"freiburg im breisgau","label":"Freiburg im Breisgau","officialName":"Freiburg im Breisgau, Stadt","ags":"08311000","state":"baden-württemberg","population":238299,"latitude":47.994786,"longitude":7.849877,"radiusKm":30},{"id":"gelsenkirchen","cityKey":"gelsenkirchen","label":"Gelsenkirchen","officialName":"Gelsenkirchen, Stadt","ags":"05513000","state":"nordrhein-westfalen","population":266199,"latitude":51.510892,"longitude":7.096064,"radiusKm":30},{"id":"halle-saale","cityKey":"halle (saale)","label":"Halle (Saale)","officialName":"Halle (Saale), Stadt","ags":"15002000","state":"sachsen-anhalt","population":226186,"latitude":51.482478,"longitude":11.970666,"radiusKm":30},{"id":"hamburg","cityKey":"hamburg","label":"Hamburg","officialName":"Hamburg, Freie und Hansestadt","ags":"02000000","state":"hamburg","population":1869473,"latitude":53.550678,"longitude":9.99697,"radiusKm":30},{"id":"hannover","cityKey":"hannover","label":"Hannover","officialName":"Hannover, Landeshauptstadt","ags":"03241001","state":"niedersachsen","population":522803,"latitude":52.374551,"longitude":9.738084,"radiusKm":30},{"id":"karlsruhe","cityKey":"karlsruhe","label":"Karlsruhe","officialName":"Karlsruhe, Stadt","ags":"08212000","state":"baden-württemberg","population":309247,"latitude":49.009626,"longitude":8.405282,"radiusKm":30},{"id":"kiel","cityKey":"kiel","label":"Kiel","officialName":"Kiel, Landeshauptstadt","ags":"01002000","state":"schleswig-holstein","population":251842,"latitude":54.321775,"longitude":10.13727,"radiusKm":30},{"id":"koeln","cityKey":"köln","label":"Köln","officialName":"Köln, Stadt","ags":"05315000","state":"nordrhein-westfalen","population":1025523,"latitude":50.938107,"longitude":6.957068,"radiusKm":30},{"id":"krefeld","cityKey":"krefeld","label":"Krefeld","officialName":"Krefeld, Stadt","ags":"05114000","state":"nordrhein-westfalen","population":230738,"latitude":51.332637,"longitude":6.56089,"radiusKm":30},{"id":"leipzig","cityKey":"leipzig","label":"Leipzig","officialName":"Leipzig, Stadt","ags":"14713000","state":"sachsen","population":615932,"latitude":51.338288,"longitude":12.377931,"radiusKm":30},{"id":"luebeck","cityKey":"lübeck","label":"Lübeck","officialName":"Lübeck, Hansestadt","ags":"01003000","state":"schleswig-holstein","population":217061,"latitude":53.866269,"longitude":10.683932,"radiusKm":30},{"id":"magdeburg","cityKey":"magdeburg","label":"Magdeburg","officialName":"Magdeburg, Landeshauptstadt","ags":"15003000","state":"sachsen-anhalt","population":244494,"latitude":52.126248,"longitude":11.632726,"radiusKm":30},{"id":"mainz","cityKey":"mainz","label":"Mainz","officialName":"Mainz, Stadt","ags":"07315000","state":"rheinland-pfalz","population":223888,"latitude":50.001959,"longitude":8.271855,"radiusKm":30},{"id":"mannheim","cityKey":"mannheim","label":"Mannheim","officialName":"Mannheim, Universitätsstadt","ags":"08222000","state":"baden-württemberg","population":319536,"latitude":49.48778,"longitude":8.466275,"radiusKm":30},{"id":"moenchengladbach","cityKey":"mönchengladbach","label":"Mönchengladbach","officialName":"Mönchengladbach, Stadt","ags":"05116000","state":"nordrhein-westfalen","population":267176,"latitude":51.194473,"longitude":6.43161,"radiusKm":30},{"id":"muenchen","cityKey":"münchen","label":"München","officialName":"München, Landeshauptstadt","ags":"09162000","state":"bayern","population":1505036,"latitude":48.137683,"longitude":11.575997,"radiusKm":30},{"id":"muenster","cityKey":"münster","label":"Münster","officialName":"Münster, Stadt","ags":"05515000","state":"nordrhein-westfalen","population":306368,"latitude":51.961908,"longitude":7.626804,"radiusKm":30},{"id":"nuernberg","cityKey":"nürnberg","label":"Nürnberg","officialName":"Nürnberg","ags":"09564000","state":"bayern","population":531159,"latitude":49.450938,"longitude":11.075269,"radiusKm":30},{"id":"oberhausen","cityKey":"oberhausen","label":"Oberhausen","officialName":"Oberhausen, Stadt","ags":"05119000","state":"nordrhein-westfalen","population":213178,"latitude":51.470317,"longitude":6.852291,"radiusKm":30},{"id":"rostock","cityKey":"rostock","label":"Rostock","officialName":"Rostock, Hanse- und Universitätsstadt","ags":"13003000","state":"mecklenburg-vorpommern","population":204929,"latitude":54.088548,"longitude":12.135993,"radiusKm":30},{"id":"stuttgart","cityKey":"stuttgart","label":"Stuttgart","officialName":"Stuttgart, Landeshauptstadt","ags":"08111000","state":"baden-württemberg","population":609365,"latitude":48.775817,"longitude":9.177734,"radiusKm":30},{"id":"wiesbaden","cityKey":"wiesbaden","label":"Wiesbaden","officialName":"Wiesbaden, Landeshauptstadt","ags":"06414000","state":"hessen","population":288584,"latitude":50.081698,"longitude":8.239138,"radiusKm":30},{"id":"wuppertal","cityKey":"wuppertal","label":"Wuppertal","officialName":"Wuppertal, Stadt","ags":"05124000","state":"nordrhein-westfalen","population":357243,"latitude":51.271288,"longitude":7.195874,"radiusKm":30}],"stateAliases":{"schleswig-holstein":"schleswig-holstein","sh":"schleswig-holstein","hamburg":"hamburg","hamburg (hanseatic city)":"hamburg","hamburg (hansestadt)":"hamburg","hh":"hamburg","lower saxony":"niedersachsen","ni":"niedersachsen","niedersachsen":"niedersachsen","bremen":"bremen","bremen (hanseatic city)":"bremen","bremen (hansestadt)":"bremen","hb":"bremen","nordrhein-westfalen":"nordrhein-westfalen","north rhine-westphalia":"nordrhein-westfalen","nw":"nordrhein-westfalen","he":"hessen","hesse":"hessen","hessen":"hessen","rheinland-pfalz":"rheinland-pfalz","rhineland-palatinate":"rheinland-pfalz","rp":"rheinland-pfalz","baden-württemberg":"baden-württemberg","bw":"baden-württemberg","bavaria":"bayern","bavaria (free state)":"bayern","bayern":"bayern","bayern (freistaat)":"bayern","by":"bayern","freistaat bayern":"bayern","saarland":"saarland","sl":"saarland","be":"berlin","berlin":"berlin","bb":"brandenburg","brandenburg":"brandenburg","mecklenburg-vorpommern":"mecklenburg-vorpommern","mecklenburg-western pomerania":"mecklenburg-vorpommern","mv":"mecklenburg-vorpommern","freistaat sachsen":"sachsen","sachsen":"sachsen","sachsen (freistaat)":"sachsen","saxony":"sachsen","saxony (free state)":"sachsen","sn":"sachsen","sachsen-anhalt":"sachsen-anhalt","saxony-anhalt":"sachsen-anhalt","st":"sachsen-anhalt","freistaat thüringen":"thüringen","th":"thüringen","thuringia":"thüringen","thuringia (free state)":"thüringen","thüringen":"thüringen","thüringen (freistaat)":"thüringen"}}`
