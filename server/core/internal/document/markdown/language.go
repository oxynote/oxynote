package markdown

import "strings"

var (
	// _languages maps each language id the picker offers to the other
	// names highlight.js accepts for it.
	_languages = map[string][]string{
		"arduino":      {"ino"},
		"bash":         {"sh", "zsh"},
		"c":            {"h"},
		"cpp":          {"c++", "cc", "cxx", "h++", "hh", "hpp", "hxx"},
		"csharp":       {"c#", "cs"},
		"css":          {},
		"curl":         {},
		"diff":         {"patch"},
		"go":           {"golang"},
		"graphql":      {"gql"},
		"ini":          {"toml"},
		"java":         {"jsp"},
		"javascript":   {"cjs", "js", "jsx", "mjs"},
		"json":         {"json5", "jsonc"},
		"kotlin":       {"kt", "kts"},
		"less":         {},
		"lua":          {},
		"makefile":     {"mak", "make", "mk"},
		"markdown":     {"md", "mkd", "mkdown"},
		"objectivec":   {"mm", "obj-c", "obj-c++", "objc", "objective-c++"},
		"perl":         {"pl", "pm"},
		"php":          {},
		"php-template": {},
		"plaintext":    {"text", "txt"},
		"python":       {"gyp", "ipython", "py"},
		"python-repl":  {"pycon"},
		"r":            {},
		"ruby":         {"gemspec", "irb", "podspec", "rb", "thor"},
		"rust":         {"rs"},
		"scss":         {},
		"shell":        {"console", "shellsession"},
		"sql":          {},
		"swift":        {},
		"typescript":   {"cts", "mts", "ts", "tsx"},
		"vbnet":        {"vb"},
		"wasm":         {},
		"xml":          {"atom", "html", "plist", "rss", "svg", "xhtml", "xjb", "xsd", "xsl"},
		"yaml":         {"yml"},
	}

	// _languageIDs maps every lowercase name in _languages to its id.
	_languageIDs = func() map[string]string {
		ids := map[string]string{}

		for id, aliases := range _languages {
			ids[id] = id

			for _, a := range aliases {
				ids[a] = id
			}
		}

		return ids
	}()
)

// pickerLanguage returns the picker id of a fence's language. A language the
// picker does not know is kept as written.
func pickerLanguage(name string) string {
	if id, ok := _languageIDs[strings.ToLower(name)]; ok {
		return id
	}

	return name
}
