package dockerlimits

import "aiseed.ai/aiseed/internal/containerargs"

// The server and agent share option arity and preserve consumed values.
// Resource conversion remains owned by this package.
func OptionArgv(rows []string) ([]string, []int) { return containerargs.OptionArgv(rows) }
func OptionArgs(rows []string) []string          { return containerargs.OptionArgs(rows) }
func OptionIndexes(args []string) []int          { return containerargs.OptionIndexes(args) }

type OptionSyntaxError = containerargs.OptionSyntaxError

func ValidateOptionSyntax(args []string) error { return containerargs.ValidateOptionSyntax(args) }
func RuntimeContextOption(name string) bool    { return containerargs.RuntimeContextOption(name) }
func RuntimeContextName(token string) string   { return containerargs.RuntimeContextName(token) }
func takesSeparateValue(token string) (bool, bool) {
	return containerargs.TakesSeparateValue(token)
}
