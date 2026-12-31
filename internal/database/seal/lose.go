package seal

import "github.com/ginsys/shelly-manager/internal/redact"

// The marks of a lost value that stood where a list of texts or a map of texts is read.
const (
	lostList = `["` + Lost + `"]`
	lostMap  = `{"` + Lost + `":"` + Lost + `"}`
)

// lostMarks are the marks by the folded name of a place; every other place takes Lost as a text.
var lostMarks = map[string]string{
	redact.FoldName("urls"):        lostList,
	redact.FoldName("secret_urls"): lostList,
	redact.FoldName("headers"):     lostMap,
}
