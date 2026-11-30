package proto

// RPCNodeCapabilities is a control-plane observation, handled by the session
// owner Hub. It must never be sent to an agent as an RPC or grant action.
const RPCNodeCapabilities = "hub.node.capabilities"
