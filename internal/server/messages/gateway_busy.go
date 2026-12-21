package messages

// ErrorModelBusy refuses an explicitly non-waiting request when every eligible
// replica has no known free run slot (ADR 0100).
const ErrorModelBusy = "MODEL_BUSY"
