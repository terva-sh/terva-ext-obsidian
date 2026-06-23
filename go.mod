module terva-ext-obsidian

go 1.22

// The terva Go SDK is the public extension-author surface. v0.109.1 is the
// pinned release: it carries the authority taxonomy (AuthorityLocalRead /
// AuthorityExternalMutate) and the host-config API (Config/OnConfig + the
// manifest `config` schema) this extension uses.
require terva.sh/terva v0.109.1

require gopkg.in/yaml.v3 v3.0.1
