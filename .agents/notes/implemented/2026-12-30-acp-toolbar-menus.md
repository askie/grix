# Session-scoped ACP command menus

## Context

A static brand catalog may list commands that the running ACP session has withdrawn.

## Decision

Treat an array in binding metadata `acp_commands` as the current native menu. Intersect built-in names with it before merging custom commands. Keep existing local status and stop commands. An explicit empty list withdraws native commands. A missing or null menu retains legacy catalog behavior.

## Alternatives

Publishing arbitrary names from the process would expand the curated catalog. Treating an empty list as missing would preserve stale options.

## Consequences

Older connectors can continue using static menus. The manual CLI profiles keep their separate `cli_commands` contract. A pending setting receipt indicates a saved preference for later use.

## Verification

See TestAcpMenuOnlyNarrowsNativeCommands and TestToolbarPendingOutcomes in the backend tests.
