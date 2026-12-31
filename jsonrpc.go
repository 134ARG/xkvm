package kvm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pion/webrtc/v4"
)

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ID      json.RawMessage `json:"id"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

type rpcResponse struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  *any            `json:"result,omitempty"` // successful void calls must encode result:null
	Error   *rpcError       `json:"error,omitempty"`
}

type JSONRPCEvent struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

func (s *Session) sendRPC(message any) {
	if s == nil {
		return
	}
	ch := s.RPCChannel.Load()
	if ch == nil || ch.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	data, err := json.Marshal(message)
	if err == nil {
		err = ch.SendText(string(data))
	}
	if err != nil {
		jsonRpcLogger.Warn().Err(err).Msg("sending RPC message")
	}
}

func writeJSONRPCEvent(event string, params any, s *Session) {
	s.sendRPC(JSONRPCEvent{JSONRPC: "2.0", Method: event, Params: params})
}

func parseRPC(data []byte) (rpcRequest, *rpcError) {
	var req rpcRequest
	if err := json.Unmarshal(data, &req); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return rpcRequest{}, &rpcError{Code: -32700, Message: "Parse error"}
		}
		return rpcRequest{}, &rpcError{Code: -32600, Message: "Invalid request"}
	}
	// Unmarshal has validated JSON syntax. Preserve numeric IDs verbatim,
	// including values that would lose precision in a float64.
	if req.Version != "2.0" || req.Method == "" || !validRPCID(req.ID) {
		return rpcRequest{}, &rpcError{Code: -32600, Message: "Invalid request"}
	}
	return req, nil
}

func validRPCID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	} // notification
	switch id[0] {
	case '{', '[', 't', 'f':
		return false
	}
	return true // string, number or null
}

// The reliable RPC channel already delivers in order. Keep fallback input on
// that path, queue config writes separately, and let slow calls run independently.
func (s *Session) onRPCMessage(msg webrtc.DataChannelMessage) {
	if !s.waitActive() {
		return
	}
	req, err := parseRPC(msg.Data)
	if err != nil {
		s.sendRPC(rpcResponse{Version: "2.0", Error: err})
		return
	}
	s.routeRPC(req)
}

func (s *Session) routeRPC(req rpcRequest) {
	method, ok := rpcHandlers[req.Method]
	if !ok {
		s.reply(req, nil, &rpcError{Code: -32601, Message: "Method not found"})
		return
	}
	switch method.mode {
	case rpcInput:
		s.runRPC(req, method)
	case rpcWrite:
		select {
		case s.rpcWrites <- req:
		case <-s.done:
		default:
			s.reply(req, nil, &rpcError{Code: -32004, Message: "Configuration queue full"})
		}
	default:
		go s.runRPC(req, method)
	}
}

func (s *Session) runRPCWrites() {
	for {
		select {
		case <-s.done:
			return
		case req := <-s.rpcWrites:
			s.runRPC(req, rpcHandlers[req.Method])
		}
	}
}

func (s *Session) runRPC(req rpcRequest, method rpcMethod) {
	if getCurrentSession() != s {
		return
	}
	if method.mode == rpcInput && !s.beginInput() {
		return
	}
	result, err := method.invoke(req.Params)
	if method.mode == rpcInput {
		s.endInput()
	}
	s.reply(req, result, err)
}

func (s *Session) reply(req rpcRequest, result any, err *rpcError) {
	// No response to notifications or retired peers.
	if len(req.ID) == 0 || getCurrentSession() != s {
		return
	}
	resp := rpcResponse{Version: "2.0", ID: req.ID, Error: err}
	if err == nil {
		resp.Result = &result
	}
	s.sendRPC(resp)
}

type rpcMode uint8

const (
	rpcAsync rpcMode = iota // queries and independent operations
	rpcWrite                // serialized config changes
	rpcInput                // ordered, protected by the USB ownership lock
)

type rpcParams map[string]json.RawMessage
type rpcCall func(rpcParams) (any, error)
type rpcMethod struct {
	mode rpcMode
	call rpcCall
}

var errInvalidParams = errors.New("invalid parameters")

func (m rpcMethod) invoke(raw json.RawMessage) (result any, failure *rpcError) {
	defer func() {
		if r := recover(); r != nil {
			jsonRpcLogger.Error().Interface("panic", r).Msg("RPC handler panic")
			failure = &rpcError{Code: -32603, Message: "Internal error"}
		}
	}()
	var params rpcParams
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &params); err != nil || params == nil {
			return nil, &rpcError{Code: -32602, Message: "Invalid params", Data: "expected named parameters"}
		}
	}
	result, err := m.call(params)
	if errors.Is(err, errInvalidParams) {
		return nil, &rpcError{Code: -32602, Message: "Invalid params", Data: err.Error()}
	}
	if err != nil {
		return nil, &rpcError{Code: -32000, Message: "Operation failed", Data: err.Error()}
	}
	return result, nil
}

// Keep the original JSON until the registered Go type is known. Do not
// coerce numbers or silently accept misspelled device settings.
func decodeRPCFields(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", errInvalidParams, err)
	}
	return nil
}

type rpcField struct {
	name string
	dst  any
}

func (p rpcParams) bind(fields ...rpcField) error {
	if len(p) != len(fields) {
		return fmt.Errorf("%w: expected %d named parameters", errInvalidParams, len(fields))
	}
	for _, f := range fields {
		v, ok := p[f.name]
		if !ok || bytes.Equal(v, []byte("null")) {
			return fmt.Errorf("%w: missing %s", errInvalidParams, f.name)
		}
		if err := decodeRPCFields(v, f.dst); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return nil
}

func query[R any](fn func() (R, error)) rpcCall {
	return func(p rpcParams) (any, error) {
		if err := p.bind(); err != nil {
			return nil, err
		}
		return fn()
	}
}

func value[R any](fn func() R) rpcCall {
	return query(func() (R, error) { return fn(), nil })
}

func action(fn func() error) rpcCall {
	return query(func() (any, error) { return nil, fn() })
}

func withArg[A, R any](name string, fn func(A) (R, error)) rpcCall {
	return func(p rpcParams) (any, error) {
		var a A
		if err := p.bind(rpcField{name, &a}); err != nil {
			return nil, err
		}
		return fn(a)
	}
}

func command[A any](name string, fn func(A) error) rpcCall {
	return withArg(name, func(a A) (any, error) { return nil, fn(a) })
}

func pair[A, B any](first, second string, fn func(A, B) error) rpcCall {
	return func(p rpcParams) (any, error) {
		var a A
		var b B
		if err := p.bind(rpcField{first, &a}, rpcField{second, &b}); err != nil {
			return nil, err
		}
		return nil, fn(a, b)
	}
}

var rpcHandlers = map[string]rpcMethod{
	"getDeviceID":          {rpcAsync, value(GetDeviceID)},
	"getNetworkState":      {rpcAsync, value(rpcGetNetworkState)},
	"getPublicIPAddresses": {rpcAsync, query(rpcGetPublicIPAddresses)},
	"getHostEvents":        {rpcAsync, withArg("query", rpcGetHostEvents)},
	"setHostEventConfig":   {rpcWrite, withArg("settings", rpcSetHostEventConfig)},
	"getDiagnostics":       {rpcAsync, query(rpcGetDiagnostics)},
	"resetConfig":          {rpcWrite, action(rpcResetConfig)},
	"getTLSState":          {rpcAsync, value(getTLSState)},
	"setTLSState":          {rpcWrite, command("state", setTLSState)},
	"getLocalLoopbackOnly": {rpcAsync, value(rpcGetLocalLoopbackOnly)},
	"setLocalLoopbackOnly": {rpcWrite, command("enabled", rpcSetLocalLoopbackOnly)},

	"getKeyboardLedState": {rpcAsync, value(rpcGetKeyboardLedState)},
	"getKeyDownState":     {rpcAsync, value(rpcGetKeysDownState)},
	"keyboardReport":      {rpcInput, keyboardReport},
	"absMouseReport":      {rpcInput, mouseReport("x", "y", rpcAbsMouseReport)},
	"relMouseReport":      {rpcInput, mouseReport("dx", "dy", rpcRelMouseReport)},
	"wheelReport":         {rpcInput, command("wheelY", rpcWheelReport)},
	"getKeyboardLayout":   {rpcAsync, value(rpcGetKeyboardLayout)},
	"setKeyboardLayout":   {rpcWrite, command("layout", rpcSetKeyboardLayout)},
	"getKeyboardMacros":   {rpcAsync, value(getKeyboardMacros)},
	"setKeyboardMacros":   {rpcWrite, command("macros", setKeyboardMacros)},
	"setJigglerState":     {rpcWrite, command("enabled", rpcSetJigglerState)},
	"setJigglerConfig":    {rpcWrite, command("jigglerConfig", rpcSetJigglerConfig)},
	"getJigglerConfig":    {rpcAsync, value(rpcGetJigglerConfig)},
	"getTimezones":        {rpcAsync, value(rpcGetTimezones)},

	"getVideoState":          {rpcAsync, query(rpcGetVideoState)},
	"setVideoTuning":         {rpcWrite, command("settings", rpcSetVideoTuning)},
	"getEDID":                {rpcAsync, query(rpcGetEDID)},
	"setEDID":                {rpcWrite, command("edid", rpcSetEDID)},
	"getVideoLogStatus":      {rpcAsync, query(rpcGetVideoLogStatus)},
	"checkBackendUpdate":     {rpcAsync, query(rpcCheckBackendUpdate)},
	"getBackendUpdateStatus": {rpcAsync, value(rpcGetBackendUpdateStatus)},
	"tryUpdateBackend":       {rpcAsync, action(rpcTryUpdateBackend)},
	"cancelBackendUpdate":    {rpcAsync, action(rpcCancelBackendUpdate)},

	"getUsbEmulationState":   {rpcAsync, query(rpcGetUsbEmulationState)},
	"setUsbEmulationState":   {rpcWrite, command("enabled", rpcSetUsbEmulationState)},
	"getUsbConfig":           {rpcAsync, value(rpcGetUsbConfig)},
	"setUsbConfig":           {rpcWrite, command("usbConfig", rpcSetUsbConfig)},
	"getUsbDevices":          {rpcAsync, value(rpcGetUsbDevices)},
	"setUsbDevices":          {rpcWrite, command("devices", rpcSetUsbDevices)},
	"getVirtualMediaState":   {rpcAsync, query(rpcGetVirtualMediaState)},
	"getStorageSpace":        {rpcAsync, query(rpcGetStorageSpace)},
	"unmountImage":           {rpcAsync, action(rpcUnmountImage)},
	"mountWithHTTP":          {rpcAsync, pair("url", "mode", rpcMountWithHTTP)},
	"mountWithStorage":       {rpcAsync, pair("filename", "mode", rpcMountWithStorage)},
	"listStorageFiles":       {rpcAsync, query(rpcListStorageFiles)},
	"deleteStorageFile":      {rpcAsync, command("filename", rpcDeleteStorageFile)},
	"startStorageFileUpload": {rpcAsync, startUpload},

	"getDCPowerState":       {rpcAsync, query(rpcGetDCPowerState)},
	"setDCPowerState":       {rpcAsync, command("enabled", rpcSetDCPowerState)},
	"setDCRestoreState":     {rpcWrite, command("state", rpcSetDCRestoreState)},
	"getActiveExtension":    {rpcAsync, query(rpcGetActiveExtension)},
	"setActiveExtension":    {rpcWrite, command("extensionId", rpcSetActiveExtension)},
	"getATXState":           {rpcAsync, value(currentATXState)},
	"setATXPowerAction":     {rpcAsync, command("action", rpcSetATXPowerAction)},
	"getGPIOChips":          {rpcAsync, value(discoverGPIOChips)},
	"getGPIOChipLines":      {rpcAsync, withArg("chip", getGPIOChipLineCount)},
	"getGPIOConfig":         {rpcAsync, value(rpcGetGPIOConfig)},
	"setGPIOConfig":         {rpcWrite, command("gpioConfig", rpcSetGPIOConfig)},
	"getSensorChips":        {rpcAsync, query(rpcGetSensorChips)},
	"getSensorConfig":       {rpcAsync, query(rpcGetSensorConfig)},
	"setSensorConfig":       {rpcWrite, command("sensorConfig", rpcSetSensorConfig)},
	"getEnvironmentMetrics": {rpcAsync, query(rpcGetEnvironmentMetrics)},
	"getVFDConfig":          {rpcAsync, value(rpcGetVFDConfig)},
	"setVFDConfig":          {rpcWrite, command("vfdConfig", rpcSetVFDConfig)},
	"getHostMetrics":        {rpcAsync, value(currentHostMetrics)},
	"getHostMetricsConfig":  {rpcAsync, value(rpcGetHostMetricsConfig)},
	"setHostMetricsConfig":  {rpcWrite, command("settings", rpcSetHostMetricsConfig)},
	"getPWMChips":           {rpcAsync, query(rpcGetPWMChips)},
	"getVUConfig":           {rpcAsync, value(rpcGetVUConfig)},
	"setVUConfig":           {rpcWrite, command("vuConfig", rpcSetVUConfig)},
	"getSerialPorts":        {rpcAsync, value(discoverSerialPorts)},
	"getSerialPortPath":     {rpcAsync, value(rpcGetSerialPortPath)},
	"setSerialPortPath":     {rpcWrite, command("path", rpcSetSerialPortPath)},
	"getSerialSettings":     {rpcAsync, query(rpcGetSerialSettings)},
	"setSerialSettings":     {rpcWrite, command("settings", rpcSetSerialSettings)},
}
