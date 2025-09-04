package main

// [Browser Request]
//       │
//       ▼
// [Go Handler] ──> [Cache Check]
//       │               │
//       │               ├── Cache Hit  → Return Data
//       │               └── Cache Miss → [PokéAPI Request]
//       │                                   │
//       │                                   ▼
//       │                               [Decode JSON]
//       │                                   │
//       │                               [Update Cache]
//       ▼
// [Prepare Data Struct]
//       ▼
// [Execute Template]
//       ▼
// [Send HTML Response]
//       ▼
// [Browser Displays Page]

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const pokeAPIBase = "https://pokeapi.co/api/v2/pokemon/"
var unlockCache = cacheMu.RUnlock
var lockCache = cacheMu.RLock

// =======================
// Data Models
// =======================

// Minimal subset of the PokéAPI response we care about
type spriteInfo struct {
	FrontDefault string `json:"front_default"`
}
type typeEntry struct {
	Slot int `json:"slot"`
	Type struct {
		Name string `json:"name"`
	} `json:"type"`
}
type statEntry struct {
	BaseStat int `json:"base_stat"`
	Stat     struct {
		Name string `json:"name"`
	} `json:"stat"`
}
type pokemon struct {
	ID      int         `json:"id"`
	Name    string      `json:"name"`
	Height  int         `json:"height"` // decimeters
	Weight  int         `json:"weight"` // hectograms
	Sprites spriteInfo  `json:"sprites"`
	Types   []typeEntry `json:"types"`
	Stats   []statEntry `json:"stats"`
}

// List endpoint response (used only to discover the first 150 names)
type listResp struct {
	Count    int `json:"count"`
	Next     any `json:"next"`
	Previous any `json:"previous"`
	Results  []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"results"`
}

// =======================
// Simple In-Memory Cache
// =======================

type cacheItem struct {
	data      pokemon
	expiresAt time.Time
}

var (
	cache   = map[string]cacheItem{} // global cache map
	cacheMu sync.RWMutex             // mutex for safe concurrent access
	ttl     = 10 * time.Minute       // TTL for cached entries
)

// =======================
// Data Fetching Helpers
// =======================

// fetchPokemon retrieves from cache or hits the PokéAPI if not cached.
// Accepts either a name (e.g., "pikachu") or an ID (e.g., "25").
func fetchPokemon(key string) (pokemon, error) {
	// Key is passed and stored in var pokemonKey for processing in this functioon.
	pokemonKey := strings.ToLower(strings.TrimSpace(key))
	// checks for empty string
	if pokemonKey == "" {
		return pokemon{}, fmt.Errorf("empty key")
	}

	// --- Try cache first ---
	// Read Lock enable, Many reads no writes.
	lockCache()
	// Check if the pokemons kley is in the cache using the Pokemon key as the search value.
	// Assisgn a cache value that matches pokemon index, theres an additional flag returned confirming if a result was found. thi is the OK var.
	cachedItem, present := cache[pokemonKey]
	// foundInCache confirms that the pokemon ID is both in the cache and hasnt expired.
	foundInCache := present && time.Now().Before(cachedItem.expiresAt)
	unlockCache()
	// if foundInCache is true we break the search and return a cached result.
	// No need to burden our network.
	if foundInCache {
		foundPokemon := cachedItem.data
		return foundPokemon, nil
	}

	// Well its not cached time to talk to the API, BEHOLD MAGIC!
	// --- Fetch from PokéAPI ---
	// Creates the search url
	url := pokeAPIBase + pokemonKey
	// Return the response to potentially 2 variables one which is the response which contains
	// a bunch of useful fields, the other is the error code in the event of a failure.
	resp, err := http.Get(url)
	// If we returned an error exit out and process the error
	if err != nil {
		return pokemon{}, err
	}
	// Looks like we got a connection, lets close that to not waste sockets, good coode hygiene
	// jajajajaja
	defer resp.Body.Close()

	// The only valid response in my test case is OK, everything else errors out.
	if resp.StatusCode != http.StatusOK {
		return pokemon{}, fmt.Errorf("pokéapi non-200: %d", resp.StatusCode)
	}

	// Register a empty value called foundPokemon to the pokemon data structure.
	var foundPokemon pokemon
	//define a decoder variable, you could do this inline but seperated for clarity.
	decoder := json.NewDecoder(resp.Body)
	// Use the decoder’s error value (not the struct data) to check success.
	// If Decode returns nil, the JSON was valid and successfully mapped into our struct.
	// If Decode returns a non-nil error, the JSON was malformed or didn’t match our struct.
	decoderCheck := decoder.Decode(&foundPokemon)
	if decoderCheck != nil {
		return pokemon{}, err
	}

	// --- Store in cache (by both ID and name for quick lookups) ---
	// Lock the cache weeeee
	lockCache()
	// generate a TTL for the new cache item, its 10m after the search.
	exp := time.Now().Add(ttl)
	// so this is fun, it caches both the name and the poke id of the pokemon because we cache efficently as hell here!
	cache[pokemonKey] = cacheItem{data: foundPokemon, expiresAt: exp}
	cache[strconv.Itoa(foundPokemon.ID)] = cacheItem{data: foundPokemon, expiresAt: exp}
	cache[strings.ToLower(foundPokemon.Name)] = cacheItem{data: foundPokemon, expiresAt: exp}
	// Unlock the cache again woooooo
	unlockCache()

	// job done mate pokemon found give it back to the boss man caller.
	return foundPokemon, nil
}

// listFirst150 fetches the first 150 Pokémon names from the list endpoint,
// then fetches each Pokémon’s detail (concurrency-limited) so we can show sprites/IDs/types.
func listFirst150() ([]pokemon, error) {
	// build me a URL to get 150 pokemon 
	url := pokeAPIBase + "?limit=150&offset=0"
	// Get url response so we can process the data
	resp, err := http.Get(url)
	// if we got an error, return the error and crash out.
	if err != nil {
		return nil, err
	}
	// If we got a response we need to close down those connections, 
	// good hygiene, I probably should have variabled this but eh.
	defer resp.Body.Close()

	// The only good response is a page ok, so if its not ok in the bin it
	//  goes and out goes the error.
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pokéapi list non-200: %d", resp.StatusCode)
	}

	// this is a similar decode as before for the json data returned, 
	// its in a single line space to consverve typing and space, 
	// if this example is unclear look at the previous function
	var listResponse listResp
	if err := json.NewDecoder(resp.Body).Decode(&listResponse); err != nil {
		return nil, err
	}

	// make is used to create a slice  which is basically an array than grow as large as required.
	names := make([]string, 0, len(listResponse.Results))
	// for each unite item in the original list do this to the current item (is _ current item)
	for _, currentPokemonListResult := range listResponse.Results {
    	 names = append(names, currentPokemonListResult.Name)
	}

	// Custom result structure for helping this function.
	type result struct {
		pokemonObject   pokemon
		err error
	}

	results := make([]result, len(names))

	// Launch concurrent fetches for each Pokémon name.
	// A WaitGroup tracks when all goroutines finish.
	// A buffered channel (semaphore) limits concurrency to maxConcurrent.
	// Each goroutine fetches one Pokémon and stores its result (data + error) 
	//   into the preallocated results slice at its own index.
	// Honestly this is some low level parallel wizardry not really api related.
	const maxConcurrent = 10
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup

	for index, name := range names {
		wg.Add(1)
		go func(idx int, n string) {
			defer wg.Done()
			sem <- struct{}{}        // acquire
			defer func() { <-sem }() // release

			pokemonReturned, e := fetchPokemon(n)
			results[idx] = result{pokemonObject: pokemonReturned, err: e}
		}(index, name)
	}
	wg.Wait()

	// Collect successes within Kanto range
	pokes := make([]pokemon, 0, len(names))
	for _, resultData := range results {
		if resultData.err == nil && resultData.pokemonObject.ID >= 1 && resultData.pokemonObject.ID <= 150 {
			pokes = append(pokes, resultData.pokemonObject)
		}
	}

	// Ensure ID ascending (list order should already be OK, but sort anyway)
	sortByID(pokes)
	return pokes, nil
}

// sortByID sorts slice in-place by Pokémon ID (ascending).
func sortByID(ps []pokemon) {
	for i := 1; i < len(ps); i++ {
		j := i
		for j > 0 && ps[j-1].ID > ps[j].ID {
			ps[j-1], ps[j] = ps[j], ps[j-1]
			j--
		}
	}
}

// uniqueTypes extracts a sorted unique list of type names (e.g., "fire", "water") from a Pokémon slice.
func uniqueTypes(ps []pokemon) []string {
	set := map[string]struct{}{}
	for _, p := range ps {
		for _, t := range p.Types {
			set[strings.ToLower(t.Type.Name)] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	// simple insertion sort is fine for small n
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j-1] > out[j] {
			out[j-1], out[j] = out[j], out[j-1]
			j--
		}
	}
	return out
}

// =======================
// HTML Templates (Search + List)
// =======================

var baseCSS = `
body { font-family: system-ui, sans-serif; max-width: 960px; margin: 2rem auto; padding: 0 1rem; }
header { display: flex; align-items: center; justify-content: space-between; gap: .75rem; margin-bottom: 1rem; }
h1 { font-size: 1.5rem; margin: 0; }
nav a { margin-left: .75rem; text-decoration: none; color: #0366d6; }
form { display: flex; gap: .5rem; margin-bottom: 1rem; }
input[type="text"] { flex: 1; padding: .6rem .8rem; font-size: 1rem; border: 1px solid #ddd; border-radius: .5rem; }
button, select { padding: .6rem .9rem; font-size: 1rem; border: 1px solid #222; background: #222; color: #fff; border-radius: .5rem; cursor: pointer; }
select { background: #fff; color: #111; border-color: #ddd; }
.card { border: 1px solid #eee; border-radius: .75rem; padding: 1rem; display: grid; grid-template-columns: 120px 1fr; gap: 1rem; align-items: center; }
.badge { display: inline-block; padding: .2rem .5rem; border-radius: .5rem; background: #f2f2f2; margin-right: .3rem; font-size: .9rem; }
.stats { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: .5rem; margin-top: .5rem; }
.stat { border: 1px solid #eee; border-radius: .5rem; padding: .4rem .6rem; }
footer { margin-top: 2rem; color: #666; font-size: .9rem; }
.error { color: #b00020; }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(160px, 1fr)); gap: 1rem; }
.tile { border: 1px solid #eee; border-radius: .75rem; padding: .75rem; text-align: center; text-decoration: none; color: inherit; background: #fff; }
.tile:hover { box-shadow: 0 6px 20px rgba(0,0,0,.06); transform: translateY(-1px); transition: all .1s ease-in-out; }
.tile img { display: block; margin: 0 auto .5rem; image-rendering: pixelated; }
.subtle { color: #666; font-size: .9rem; }
.filters { display: grid; grid-template-columns: 1fr 220px; gap: .5rem; margin-bottom: 1rem; }
@media (max-width: 560px) { .filters { grid-template-columns: 1fr; } }
.hidden { display: none !important; }
`

// ---------- Search/Detail Page Template ----------
var searchTmpl = template.Must(template.New("search").Funcs(template.FuncMap{
	"title": strings.Title,
	"kg": func(hg int) string { return strconv.FormatFloat(float64(hg)/10.0, 'f', 1, 64) + " kg" },
	"m":  func(dm int) string { return strconv.FormatFloat(float64(dm)/10.0, 'f', 1, 64) + " m" },
}).Parse(`
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Go Pokédex — Search</title>
<style>` + baseCSS + `</style>
</head>
<body>
<header>
  <h1>Go Pokédex — Search</h1>
  <nav>
    <a href="/">Search</a>
    <a href="/kanto">Kanto (1–150)</a>
  </nav>
</header>

<!-- Search Form -->
<form action="/" method="GET">
  <input type="text" name="q" placeholder="Search by name or ID (e.g., bulbasaur or 1)" value="{{.Query}}">
  <button type="submit">Search</button>
</form>

<!-- Error Message -->
{{if .Error}}
  <p class="error">{{.Error}}</p>
{{end}}

<!-- Pokémon Card -->
{{if .Pokemon}}
<div class="card">
  <div>
    {{if .Pokemon.Sprites.FrontDefault}}
    <img src="{{.Pokemon.Sprites.FrontDefault}}" alt="{{.Pokemon.Name}} sprite" width="120" height="120" />
    {{end}}
  </div>
  <div>
    <h2>#{{.Pokemon.ID}} — {{title .Pokemon.Name}}</h2>
    <p>
      {{range .Pokemon.Types}}
        <span class="badge">{{title .Type.Name}}</span>
      {{end}}
    </p>
    <p>Height: {{m .Pokemon.Height}} · Weight: {{kg .Pokemon.Weight}}</p>
    <div class="stats">
      {{range .Pokemon.Stats}}
        <div class="stat">{{title .Stat.Name}}: {{.BaseStat}}</div>
      {{end}}
    </div>
  </div>
</div>
{{else}}
  <p>Try searching for a Pokémon like <strong>bulbasaur</strong>, <strong>charmander</strong>, <strong>squirtle</strong>, or an ID like <strong>25</strong>.</p>
{{end}}

<footer>
  Data from <a href="https://pokeapi.co" target="_blank" rel="noreferrer">PokéAPI</a>. Cached for {{.TTL}} to reduce requests.
</footer>
</body>
</html>
`))

// ---------- Kanto Grid Template (1–150) with Type Filter ----------
var kantoTmpl = template.Must(template.New("kanto").Parse(`
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Go Pokédex — Kanto (1–150)</title>
<style>` + baseCSS + `</style>
</head>
<body>
<header>
  <h1>Go Pokédex — Kanto (1–150)</h1>
  <nav>
    <a href="/">Search</a>
    <a href="/kanto">Kanto (1–150)</a>
  </nav>
</header>

<!-- Filters: text (name/ID) + type dropdown -->
<div class="filters">
  <input id="filter" type="text" placeholder="Filter by name or exact ID (client-side)" oninput="applyFilters()"/>
  <select id="typeFilter" onchange="applyFilters()">
    <option value="">Any type</option>
    {{range .Types}}
      <option value="{{.}}">{{.}}</option>
    {{end}}
  </select>
</div>

<!-- Grid -->
<div class="grid" id="grid">
  {{range .List}}
  <a class="tile"
     data-name="{{.Name}}"
     data-id="{{.ID}}"
     data-types="{{range $i, $t := .Types}}{{if $i}},{{end}}{{ $t.Type.Name }}{{end}}"
     href="/?q={{.Name}}">
    {{if .Sprites.FrontDefault}}
      <img src="{{.Sprites.FrontDefault}}" width="96" height="96" alt="{{.Name}} sprite" />
    {{end}}
    <div><strong>#{{.ID}}</strong> — {{.Name}}</div>
    <div class="subtle">Tap for details</div>
  </a>
  {{end}}
</div>

<footer>
  Data from <a href="https://pokeapi.co" target="_blank" rel="noreferrer">PokéAPI</a>. Cached for {{.TTL}} to reduce requests.
</footer>

<script>
// --- Client-side filtering logic (name/ID + type) ---
function applyFilters() {
  const q = (document.getElementById('filter').value || '').toLowerCase().trim();
  const t = (document.getElementById('typeFilter').value || '').toLowerCase().trim();
  const tiles = document.querySelectorAll('.tile');

  tiles.forEach(tile => {
    const name = tile.getAttribute('data-name').toLowerCase();
    const id = tile.getAttribute('data-id');
    const types = (tile.getAttribute('data-types') || '').toLowerCase().split(',').map(s => s.trim());

    const matchesText = !q || name.includes(q) || id === q;
    const matchesType = !t || types.includes(t);

    if (matchesText && matchesType) tile.classList.remove('hidden');
    else tile.classList.add('hidden');
  });
}
</script>
</body>
</html>
`))

// =======================
// HTTP Handlers
// =======================

// Search/detail page ("/")
func handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var p pokemon
	var err error

	if q != "" {
		p, err = fetchPokemon(q)
		// Optional hard filter for Kanto only:
		// if err == nil && (p.ID < 1 || p.ID > 150) { err = fmt.Errorf("outside Kanto range") }
	}

	data := struct {
		Query   string
		Pokemon pokemon
		Error   string
		TTL     string
	}{
		Query: q,
		TTL:   ttl.String(),
	}

	if err != nil {
		data.Error = "Not found or API error. Try another name/ID (e.g., 'pikachu' or '25')."
	} else if q != "" {
		data.Pokemon = p
	}

	if err := searchTmpl.Execute(w, data); err != nil {
		log.Println("template error:", err)
	}
}

// Kanto grid page ("/kanto")
func handleKanto(w http.ResponseWriter, r *http.Request) {
	pokes, err := listFirst150()
	if err != nil {
		http.Error(w, "Failed to load Kanto list. Please try again.", http.StatusBadGateway)
		log.Println("kanto fetch error:", err)
		return
	}

	// Build unique sorted type list for dropdown
	types := uniqueTypes(pokes)

	data := struct {
		List  []pokemon
		Types []string
		TTL   string
	}{
		List:  pokes,
		Types: types,
		TTL:   ttl.String(),
	}

	if err := kantoTmpl.Execute(w, data); err != nil {
		log.Println("template error:", err)
	}
}

// =======================
// Main Function
// =======================

func main() {
	http.HandleFunc("/", handleSearch)
	http.HandleFunc("/kanto", handleKanto)

	log.Println("listening on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
