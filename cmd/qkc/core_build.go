package main

import (
	"fmt"
	"strings"

	"github.com/marzeq/qk/loader"
	qktarget "github.com/marzeq/qk/target"
)

// core.build is supplied by the compiler so it is available with -nostdlib.
// Its values describe the selected target, including during cross compilation.
func coreBuildSource(config loader.StageConfig, args []string) string {
	facts := qktarget.Facts(config.TargetTriple, config.Freestanding)
	host := qktarget.Facts("", false)
	mode := "Debug"
	if config.ReleaseMode == loader.StageRelease {
		mode = "Release"
	}
	var literals []string
	for _, arg := range args {
		var quoted strings.Builder
		quoted.WriteByte('"')
		for _, r := range arg {
			switch r {
			case '\\':
				quoted.WriteString(`\\`)
			case '"':
				quoted.WriteString(`\"`)
			case '\n':
				quoted.WriteString(`\n`)
			case '\r':
				quoted.WriteString(`\r`)
			case '\t':
				quoted.WriteString(`\t`)
			case '\b':
				quoted.WriteString(`\b`)
			case '\f':
				quoted.WriteString(`\f`)
			case '\v':
				quoted.WriteString(`\v`)
			case '\a':
				quoted.WriteString(`\a`)
			default:
				quoted.WriteRune(r)
			}
		}
		quoted.WriteByte('"')
		literals = append(literals, quoted.String())
	}
	argsValue := "---"
	storage := ""
	if len(literals) != 0 {
		storage = fmt.Sprintf("let args_storage: [%d]str = [%s]\n", len(literals), strings.Join(literals, ", "))
		argsValue = "args_storage[:]"
	}
	return fmt.Sprintf(`module core.build
pub let OperatingSystem = enum { Unknown, Windows, Linux, MacOS, FreeBSD, OpenBSD, NetBSD, DragonFly, WASI }
pub let Architecture = enum { Unknown, X86, X86_64, ARM32, AArch64, Wasm32, Wasm64 }
pub let TargetEnvironment = enum { Unknown, GNU, MSVC, Musl }
pub let BuildMode = enum { Debug, Release }
pub let ExecutionContext = enum { Runtime, CompileTime }
pub let os: OperatingSystem = $.%s
pub let arch: Architecture = $.%s
pub let environment: TargetEnvironment = $.%s
pub let host_os: OperatingSystem = $.%s
pub let host_arch: Architecture = $.%s
pub let host_environment: TargetEnvironment = $.%s
pub let context: ExecutionContext = $.Runtime
pub let release_mode: BuildMode = $.%s
pub let pointer_bits: usz = $%d
pub let c_char_signed: bool = $%t
pub let freestanding: bool = $%t
pub let has_libc: bool = $%t
pub let has_filesystem: bool = $%t
pub let has_environment: bool = $%t
pub let has_process_exit: bool = $%t
%s
pub let args: []str = %s
pub let file(): str @compiler_impl
`, facts.OS, facts.Architecture, facts.Environment, host.OS, host.Architecture, host.Environment,
		mode, facts.PointerBits, facts.CCharSigned, config.Freestanding,
		facts.HasHostedCapabilities, facts.HasHostedCapabilities, facts.HasHostedCapabilities, facts.HasHostedCapabilities,
		storage, argsValue)
}
