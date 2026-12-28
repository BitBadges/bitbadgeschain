package precompile

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// LogPrecompileUsage logs precompile method usage for monitoring
func LogPrecompileUsage(ctx sdk.Context, methodName string, success bool, gasUsed uint64, err error) {
	// Emit event for monitoring
	event := sdk.NewEvent(
		"precompile_usage",
		sdk.NewAttribute(sdk.AttributeKeyModule, "evm_precompile"),
		sdk.NewAttribute("precompile", "sendmanager"),
		sdk.NewAttribute("method", methodName),
		sdk.NewAttribute("success", fmt.Sprintf("%t", success)),
	)

	if err != nil {
		event = event.AppendAttributes(
			sdk.NewAttribute("error", err.Error()),
		)
	}

	if gasUsed > 0 {
		event = event.AppendAttributes(
			sdk.NewAttribute("gas_used", fmt.Sprintf("%d", gasUsed)),
		)
	}

	ctx.EventManager().EmitEvent(event)
}
