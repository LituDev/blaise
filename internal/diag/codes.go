package diag

// Stable diagnostic codes. Never renumber; retire a code instead of reusing it.
//
//	L0xx  lexical
//	P0xx  syntax
//	F0xx  formatting
//	N0xx  naming
//	S0xx  section order and file structure
//	Z0xx  size limits
//	T0xx  project tree and project.toml
//	C0xx  names and types
//	V0xx  proof obligations
const (
	LexBadChar        = "L001" // character not allowed in source
	LexBadNumber      = "L002" // malformed numeric literal
	LexBadEscape      = "L003" // unknown escape in text literal
	LexUnterminated   = "L004" // text literal not closed on its line
	LexSemicolon      = "L005" // semicolons are not used
	LexBadUTF8        = "L006" // invalid UTF-8
	LexInterpolation  = "L007" // ${ in a text literal: there is no interpolation
	SynUnexpected     = "P001" // unexpected token
	SynUnclosed       = "P002" // bracket not closed
	SynChainedCompare = "P003" // comparisons do not chain
	SynBitCompare     = "P004" // & | ^ beside a comparison needs parentheses
	SynMultiStmt      = "P005" // one statement per line
	SynBadPlace       = "P006" // left side of assignment is not a place
	SynGoKind         = "P007" // go without light or heavy
	FmtUnformatted    = "F001" // file differs from blaise fmt output
	NameValue         = "N001" // value, function, field, table or module not snake_case
	NameType          = "N002" // type or variant not PascalCase
	NameConst         = "N003" // constant not UPPER_SNAKE
	SecOrder          = "S001" // item out of section order
	SecNotAllowed     = "S002" // item not allowed in this kind of file
	SecMissingImpl    = "S003" // public function has no body in the .blz
	SecSignature      = "S004" // .blz signature differs from the .api.blz
	SecPublicOrder    = "S005" // public functions not in .api.blz order
	SecClauseRepeat   = "S006" // public function repeats its clauses in the .blz
	SecBodyInSurface  = "S007" // function body in a .api.blz
	SecNoBody         = "S008" // private function without a body
	SecDuplicate      = "S009" // name declared twice
	SizeFnLines       = "Z001" // function body too long
	SizeFileLines     = "Z002" // file too long
	SizeNesting       = "Z003" // blocks nested too deeply
	SizeParams        = "Z004" // too many parameters
	TreeNoManifest    = "T001" // project.toml missing
	TreeManifest      = "T002" // project.toml does not match the schema
	TreeNoSrc         = "T003" // src/ missing
	TreeMain          = "T004" // main.blz missing in a bin, or present in a lib
	TreeUnpaired      = "T005" // .blz without .api.blz or the reverse
	TreeStrayFile     = "T006" // file not allowed in this place
	TreeModuleName    = "T007" // module path segment not snake_case
	TreeMainSurface   = "T008" // main.api.blz must not exist
	TreePart          = "T009" // module parts: too many, or beside modules
	CheckUnknown      = "C001" // name not declared
	CheckType         = "C002" // type mismatch
	CheckArgs         = "C003" // wrong arguments to a call
	CheckUnhandled    = "C004" // result or optional used where a plain value is needed
	CheckHandle       = "C005" // handling that does not apply
	CheckFail         = "C006" // fail with a value outside the function's error type
	CheckReturn       = "C007" // wrong or missing return
	CheckAssign       = "C008" // assignment to something that is not a mutable place
	CheckDropped      = "C009" // value of an expression statement dropped
	CheckLiteral      = "C010" // literal without a type, or outside its type
	CheckOperator     = "C011" // operator not defined for the operand types
	CheckMatch        = "C012" // match not exhaustive, or pattern of the wrong type
	CheckRange        = "C013" // integer range outside I64 and U64
	CheckCapability   = "C014" // capability used where it is not allowed
	CheckUnsupported  = "C015" // construct not supported by this compiler yet
	CheckDecl         = "C016" // invalid declaration
	CheckMain         = "C017" // wrong signature for main
	CheckLoop         = "C018" // break or continue outside a loop
	CheckUninit       = "C019" // variable used before it is initialised
	CheckEffect       = "C020" // table or state access not covered by reads/writes
	CheckView         = "C021" // table accessed while a conflicting row view is live
	CheckMoved        = "C022" // value used after it was moved
	CheckRecursion    = "C023" // recursion without a depth, mutual recursion, or stack too large
	CheckForeign      = "C024" // invalid foreign declaration or use of an owned handle
	CheckTask         = "C027" // a task not joined on every path, or a task or channel misused
	CheckTaskState    = "C028" // a task's state or library reached by code outside it
	CheckClosedArm    = "C029" // a select without a closed arm for a channel, or without a timeout arm
	CheckUnused       = "C030" // a value bound and never used, whose name does not start with _
	CheckUnusedUse    = "C031" // a use line whose module the file never names
	CheckUnusedItem   = "C032" // a private item the program never reaches outside the tests
	CheckTestOnly     = "C033" // the program names what only the test build has
	CheckGeneric      = "C034" // a type or function parameter declared or given wrongly, or not known
	CheckOrder        = "C035" // a part of an expression changes what an earlier part reads, or a condition asked for each row does more than read
	CheckMayBlock     = "C036" // a light task reaches C code that may block
	CheckParallel     = "C037" // a block of a parallel for does what would depend on time, or on another part
	ProveRange        = "V001" // value not proven to fit its range
	ProveIndex        = "V002" // index or slice bound not proven
	ProveDivisor      = "V003" // divisor not proven nonzero
	ProveRequires     = "V004" // precondition not proven at a call
	ProveEnsures      = "V005" // postcondition not proven at a return
	ProveShift        = "V006" // shift amount not proven below the width
	ProveSolver       = "V007" // the solver failed or is missing
	ProveLive         = "V008" // row ID not proven live for at / edit_at
	ProveAlways       = "V009" // a failure is discarded, or a value clamped or wrapped, every time
	ProveSeen         = "V010" // a failure that can happen is replaced or left on without being looked at
	ProveLoop         = "V011" // a range loop not proven to run at most loop_max times
)
