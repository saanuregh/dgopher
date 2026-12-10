package db

var _ engineRules = unknownEngine{}

// unknownEngine answers for an ID no build knows, as one read from a
// project file of a later version: SQL that holds transactions, but with
// no Dialect.
type unknownEngine struct{ id Engine }

func (u unknownEngine) Label() string                 { return string(u.id) }
func (u unknownEngine) Base() Engine                  { return u.id }
func (unknownEngine) ColorHex() string                { return "#737373" }
func (unknownEngine) Mark() string                    { return "DB" }
func (unknownEngine) DefaultPort() int                { return 0 }
func (unknownEngine) DefaultUser() string             { return "" }
func (unknownEngine) Kind() EngineKind                { return KindSQL }
func (unknownEngine) Transactions() bool              { return true }
func (unknownEngine) Savepoints() bool                { return false }
func (unknownEngine) TransactionalDDL() bool          { return false }
func (unknownEngine) DatabaseField() (string, string) { return "Database", "" }
func (unknownEngine) urlSchemes() []string            { return nil }
func (unknownEngine) containerImage() containerImage  { return containerImage{} }
func (unknownEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return nil
}
func (unknownEngine) CloudIdentities() []Identity      { return nil }
func (unknownEngine) ClearTextPassword() bool          { return false }
func (unknownEngine) OffersCancelChoice() bool         { return false }
func (unknownEngine) WarpgatePort() int                { return 0 }
func (unknownEngine) ServerEnforcesReadOnly() bool     { return false }
func (unknownEngine) ServerReadOnlySince() string      { return "" }
func (unknownEngine) DatabasesNeedOwnConnection() bool { return false }

func (unknownEngine) ActivityPages() []ActivityPage { return nil }

func (unknownEngine) DefaultSchemaName() string { return "" }

func (unknownEngine) FileExtensions() []string { return nil }
