package ocpp

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

// OCPP 2.0.1 for the simulated charger. The charger keeps one model of its
// connectors, transactions and charging profiles; this file speaks it in
// 2.0.1. Each connector is its own EVSE with one connector: EVSE n,
// connector 1.

// Why a transaction ended, in the words of both versions.
type stopReason struct {
	stopped string // 2.0.1 stoppedReason
	trigger string // 2.0.1 triggerReason
}

var (
	stopRemote         = stopReason{"Remote", "RemoteStop"}
	stopLocal          = stopReason{"Local", "StopAuthorized"}
	stopEVDisconnected = stopReason{"EVDisconnected", "EVCommunicationLost"}
	stopUnlock         = stopReason{"Other", "UnlockCommand"}
	stopFault          = stopReason{"Other", "AbnormalCondition"}
)

// SetOCPPVersion sets the protocol the charger speaks: "1.6" or "2.0.1". A
// connected charger drops its connection and dials again in the new one.
func (s *Server) SetOCPPVersion(v string) {
	v = NormalizeVersion(v)
	s.mu.Lock()
	changed := s.version != v
	s.version = v
	conn := s.wsConn
	s.mu.Unlock()
	if changed && conn != nil {
		conn.Close()
	}
}

// OCPPVersion is the protocol the charger is set to speak.
func (s *Server) OCPPVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.versionLocked()
}

func (s *Server) versionLocked() string {
	if s.version == "" {
		return Version16
	}
	return s.version
}

// speaks201 says whether the charger speaks 2.0.1 now: on the connection it
// has, or, offline, on the next one.
func (s *Server) speaks201() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.speaks201Locked()
}

func (s *Server) speaks201Locked() bool {
	if s.wsConn != nil && s.session != "" {
		return s.session == Version201
	}
	return s.versionLocked() == Version201
}

// beginSession records the protocol a new connection speaks: the
// subprotocol the peer agreed, or the configured one when it named none.
func (s *Server) beginSession(conn *websocket.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wsConn = conn
	s.session = s.versionLocked()
	switch conn.Subprotocol() {
	case Subprotocol(Version201):
		s.session = Version201
	case Subprotocol(Version16):
		s.session = Version16
	}
}

// serverUpgrader offers both protocols, the configured one first. The
// charger speaks whichever the Central System picks.
func (s *Server) serverUpgrader() *websocket.Upgrader {
	first := s.OCPPVersion()
	other := Version201
	if first == Version201 {
		other = Version16
	}
	return &websocket.Upgrader{
		CheckOrigin:  func(r *http.Request) bool { return true },
		Subprotocols: []string{Subprotocol(first), Subprotocol(other)},
	}
}

// connectorStatus201 maps the charger's 1.6 connector state to 2.0.1's.
// Every state with a car plugged in is Occupied; the rest is in the
// transaction's chargingState.
func connectorStatus201(status string) string {
	switch status {
	case StatusPreparing, StatusCharging, StatusSuspendedEV, StatusSuspendedEVSE, StatusFinishing:
		return connectorStatusOccupied201
	}
	return status
}

// chargingState201 maps a connector state to a transaction's chargingState.
func chargingState201(status string) string {
	switch status {
	case StatusCharging, StatusSuspendedEV, StatusSuspendedEVSE:
		return status
	case StatusPreparing, StatusFinishing:
		return "EVConnected"
	}
	return "Idle"
}

func (s *Server) txOnConnectorLocked(connectorId int) *Transaction {
	for _, tx := range s.transactions {
		if tx.ConnectorID == connectorId {
			return tx
		}
	}
	return nil
}

// txID201Locked gives a transaction its 2.0.1 id: the charging station
// names its transactions, at most 36 characters.
func (s *Server) txID201Locked(tx *Transaction) string {
	if tx.TxID201 == "" {
		s.txSeq201++
		tx.TxID201 = fmt.Sprintf("%s-%x-%d", s.serialNumber, tx.StartTime.Unix(), s.txSeq201)
	}
	return tx.TxID201
}

func (s *Server) sendBootNotification201() (json.RawMessage, error) {
	s.mu.RLock()
	req := BootNotificationRequest201{
		Reason: "PowerUp",
		ChargingStation: ChargingStation201{
			SerialNumber:    s.serialNumber,
			Model:           s.model,
			VendorName:      s.vendor,
			FirmwareVersion: "1.0.0",
		},
	}
	s.mu.RUnlock()
	return s.sendRequest(ActionBootNotification, req)
}

// sendStatusNotification201 reports a connector, and, inside a transaction
// that has started, a changed charging state.
func (s *Server) sendStatusNotification201(connectorId int, status string) {
	if connectorId == 0 {
		// 2.0.1 reports the connectors of EVSEs; the station itself has
		// no StatusNotification.
		return
	}
	s.sendRequest(ActionStatusNotification, StatusNotificationRequest201{
		Timestamp:       FormatTimestamp(time.Now()),
		ConnectorStatus: connectorStatus201(status),
		EvseId:          connectorId,
		ConnectorId:     1,
	})

	s.mu.Lock()
	var ev *TransactionEventRequest201
	if tx := s.txOnConnectorLocked(connectorId); tx != nil && tx.started201 {
		if cs := chargingState201(status); cs != tx.chargingState201 {
			tx.chargingState201 = cs
			e := s.txEventLocked(tx, transactionEventUpdated201, "ChargingStateChanged")
			ev = &e
		}
	}
	s.mu.Unlock()
	if ev != nil {
		s.sendTxRequest(ActionTransactionEvent, *ev, nil)
	}
}

// txEventLocked builds the transaction's next event and counts it.
func (s *Server) txEventLocked(tx *Transaction, eventType, trigger string) TransactionEventRequest201 {
	connector := 1
	ev := TransactionEventRequest201{
		EventType:     eventType,
		Timestamp:     FormatTimestamp(time.Now()),
		TriggerReason: trigger,
		SeqNo:         tx.seqNo201,
		TransactionInfo: TransactionInfo201{
			TransactionId: s.txID201Locked(tx),
			ChargingState: tx.chargingState201,
		},
		Evse: &EVSE201{Id: tx.ConnectorID, ConnectorId: &connector},
	}
	tx.seqNo201++
	return ev
}

func energySample201(wh float64, context string) SampledValue201 {
	return SampledValue201{
		Value:         float64(int64(wh)),
		Context:       context,
		Measurand:     "Energy.Active.Import.Register",
		UnitOfMeasure: &UnitOfMeasure201{Unit: "Wh"},
	}
}

// samples201Locked is what the 1.6 MeterValues carries, in 2.0.1's shape.
func (s *Server) samples201Locked(conn *Connector, context string) []SampledValue201 {
	avgVoltage := (s.voltageL1 + s.voltageL2 + s.voltageL3) / 3.0
	phases := 3.0
	if conn.Phases == 1 {
		phases = 1
	}
	offered := 0.0
	if avgVoltage > 0 {
		offered = conn.CurrentPower / (phases * avgVoltage)
	}
	if offered < 0 {
		offered = 0
	}
	round := func(v float64, digits int) float64 {
		f, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', digits, 64), 64)
		return f
	}
	unit := func(u string) *UnitOfMeasure201 { return &UnitOfMeasure201{Unit: u} }
	return []SampledValue201{
		energySample201(conn.EnergyWh, context),
		{Value: round(offered, 3), Measurand: "Current.Offered", UnitOfMeasure: unit("A"), Context: context},
		{Value: round(conn.CurrentPower, 0), Measurand: "Power.Active.Import", UnitOfMeasure: unit("W"), Context: context},
		{Value: round(s.currentL1, 3), Measurand: "Current.Import", Phase: "L1", UnitOfMeasure: unit("A"), Context: context},
		{Value: round(s.currentL2, 3), Measurand: "Current.Import", Phase: "L2", UnitOfMeasure: unit("A"), Context: context},
		{Value: round(s.currentL3, 3), Measurand: "Current.Import", Phase: "L3", UnitOfMeasure: unit("A"), Context: context},
		{Value: round(s.voltageL1, 2), Measurand: "Voltage", Phase: "L1-N", UnitOfMeasure: unit("V"), Context: context},
		{Value: round(s.voltageL2, 2), Measurand: "Voltage", Phase: "L2-N", UnitOfMeasure: unit("V"), Context: context},
		{Value: round(s.voltageL3, 2), Measurand: "Voltage", Phase: "L3-N", UnitOfMeasure: unit("V"), Context: context},
	}
}

// startTransaction201 sends the transaction's Started event. It runs once
// per transaction, from whichever of start or end comes first.
func (s *Server) startTransaction201(connectorId int, idTag string) {
	s.mu.Lock()
	var tx *Transaction
	for _, t := range s.transactions {
		if t.ConnectorID == connectorId && t.IdTag == idTag {
			tx = t
			break
		}
	}
	if tx == nil || tx.started201 {
		s.mu.Unlock()
		return
	}
	ev := s.startedEventLocked(tx)
	s.mu.Unlock()
	s.sendTxRequest(ActionTransactionEvent, ev, nil)
}

func (s *Server) startedEventLocked(tx *Transaction) TransactionEventRequest201 {
	tx.started201 = true
	if c := s.connectors[tx.ConnectorID]; c != nil {
		tx.chargingState201 = chargingState201(c.Status)
	}
	trigger := "Authorized"
	tokenType := "Local"
	if tx.RemoteStartID != nil {
		trigger = "RemoteStart"
		tokenType = "Central"
	}
	ev := s.txEventLocked(tx, transactionEventStarted201, trigger)
	ev.TransactionInfo.RemoteStartId = tx.RemoteStartID
	ev.IdToken = &IdToken201{IdToken: tx.IdTag, Type: tokenType}
	ev.MeterValue = []MeterValue201{{
		Timestamp:    FormatTimestamp(tx.StartTime),
		SampledValue: []SampledValue201{energySample201(float64(tx.MeterStart), "Transaction.Begin")},
	}}
	return ev
}

// endTransaction reports that tx ended, in the protocol the charger speaks.
func (s *Server) endTransaction(tx *Transaction, meterStop int, why stopReason) {
	if !s.speaks201() {
		s.mu.RLock()
		id, idTag := tx.ID, tx.IdTag
		s.mu.RUnlock()
		s.sendStopTransaction(id, idTag, meterStop)
		return
	}
	s.mu.Lock()
	var started *TransactionEventRequest201
	if !tx.started201 {
		e := s.startedEventLocked(tx)
		started = &e
	}
	tx.chargingState201 = ""
	ev := s.txEventLocked(tx, transactionEventEnded201, why.trigger)
	ev.TransactionInfo.StoppedReason = why.stopped
	ev.MeterValue = []MeterValue201{{
		Timestamp:    FormatTimestamp(time.Now()),
		SampledValue: []SampledValue201{energySample201(float64(meterStop), "Transaction.End")},
	}}
	s.mu.Unlock()
	if started != nil {
		s.sendTxRequest(ActionTransactionEvent, *started, nil)
	}
	s.sendTxRequest(ActionTransactionEvent, ev, nil)
}

// sendTransactionUpdated reports a transaction's meter. It is not queued
// while offline: the ended event carries the meter that counts.
func (s *Server) sendTransactionUpdated(tx *Transaction, trigger string) {
	s.mu.Lock()
	conn := s.connectors[tx.ConnectorID]
	if s.wsConn == nil || conn == nil || !tx.started201 || s.transactions[tx.ID] != tx {
		s.mu.Unlock()
		return
	}
	ev := s.txEventLocked(tx, transactionEventUpdated201, trigger)
	ev.MeterValue = []MeterValue201{{
		Timestamp:    FormatTimestamp(time.Now()),
		SampledValue: s.samples201Locked(conn, "Sample.Periodic"),
	}}
	if trigger == "Trigger" {
		ev.MeterValue[0].SampledValue = s.samples201Locked(conn, "Trigger")
	}
	s.mu.Unlock()
	s.sendRequest(ActionTransactionEvent, ev)
}

func (s *Server) activeTransactions(evseId int) []*Transaction {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Transaction
	for _, tx := range s.transactions {
		if evseId == 0 || tx.ConnectorID == evseId {
			out = append(out, tx)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectorID < out[j].ConnectorID })
	return out
}

// handleCall201 answers a CALL from a 2.0.1 Central System.
func (s *Server) handleCall201(messageId, action string, payload json.RawMessage) {
	var response interface{}
	var err error
	decode := func(v interface{}) bool {
		err = json.Unmarshal(payload, v)
		return err == nil
	}

	switch action {
	case ActionRequestStartTransaction:
		var req RequestStartTransactionRequest201
		if decode(&req) {
			response = s.handleRequestStart201(req)
		}
	case ActionRequestStopTransaction:
		var req RequestStopTransactionRequest201
		if decode(&req) {
			response = s.handleRequestStop201(req)
		}
	case ActionGetTransactionStatus:
		var req GetTransactionStatusRequest201
		if decode(&req) {
			response = s.handleGetTransactionStatus201(req)
		}
	case ActionSetChargingProfile:
		var req SetChargingProfileRequest201
		if decode(&req) {
			response = s.handleSetChargingProfile201(req)
		}
	case ActionClearChargingProfile:
		var req ClearChargingProfileRequest201
		if decode(&req) {
			response = s.handleClearChargingProfile201(req)
		}
	case ActionGetCompositeSchedule:
		var req GetCompositeScheduleRequest201
		if decode(&req) {
			response = s.handleGetCompositeSchedule201(req)
		}
	case ActionGetVariables:
		var req GetVariablesRequest201
		if decode(&req) {
			response = s.handleGetVariables201(req)
		}
	case ActionSetVariables:
		var req SetVariablesRequest201
		if decode(&req) {
			response = s.handleSetVariables201(req)
		}
	case ActionGetBaseReport:
		var req GetBaseReportRequest201
		if decode(&req) {
			response = s.handleGetBaseReport201(req)
		}
	case ActionReset:
		var req ResetRequest201
		if decode(&req) {
			typ := "Soft"
			if req.Type == "Immediate" {
				typ = "Hard"
			}
			response = &StatusResponse201{Status: s.handleReset(ResetRequest{Type: typ}).Status}
		}
	case ActionTriggerMessage:
		var req TriggerMessageRequest201
		if decode(&req) {
			response = s.handleTriggerMessage201(req)
		}
	case ActionChangeAvailability:
		var req ChangeAvailabilityRequest201
		if decode(&req) {
			id := 0
			if req.Evse != nil {
				id = req.Evse.Id
			}
			r := s.handleChangeAvailability(ChangeAvailabilityRequest{ConnectorId: id, Type: req.OperationalStatus})
			response = &StatusResponse201{Status: r.Status}
		}
	case ActionUnlockConnector:
		var req UnlockConnectorRequest201
		if decode(&req) {
			response = s.handleUnlockConnector201(req)
		}
	case ActionGetLocalListVersion:
		response = &GetLocalListVersionResponse201{VersionNumber: 0}
	case ActionSendLocalList, ActionClearCache, ActionDataTransfer:
		response = &StatusResponse201{Status: "Accepted"}
	default:
		log.Printf("[%s] Unknown 2.0.1 action: %s", s.serialNumber, action)
		s.sendError(messageId, "NotImplemented", "Action not implemented", nil)
		return
	}

	if err != nil {
		s.sendError(messageId, "FormatViolation", err.Error(), nil)
		return
	}
	s.sendResponse(messageId, response)
}

func (s *Server) handleRequestStart201(req RequestStartTransactionRequest201) *RequestStartTransactionResponse201 {
	connectorId := 0
	if req.EvseId != nil {
		connectorId = *req.EvseId
	}
	var profile *ChargingProfile
	if req.ChargingProfile != nil {
		if req.ChargingProfile.ChargingProfilePurpose != "TxProfile" {
			return &RequestStartTransactionResponse201{Status: "Rejected"}
		}
		p, ok := profileFrom201(*req.ChargingProfile)
		if !ok {
			return &RequestStartTransactionResponse201{Status: "Rejected"}
		}
		profile = &p
	}
	id := req.RemoteStartId
	if _, ok := s.remoteStart(connectorId, req.IdToken.IdToken, profile, &id); !ok {
		return &RequestStartTransactionResponse201{Status: "Rejected"}
	}
	return &RequestStartTransactionResponse201{Status: "Accepted"}
}

func (s *Server) handleRequestStop201(req RequestStopTransactionRequest201) *StatusResponse201 {
	s.mu.RLock()
	var found *Transaction
	for _, tx := range s.transactions {
		if tx.TxID201 == req.TransactionId {
			found = tx
			break
		}
	}
	s.mu.RUnlock()
	if found == nil || !s.remoteStop(found) {
		return &StatusResponse201{Status: "Rejected"}
	}
	return &StatusResponse201{Status: "Accepted"}
}

func (s *Server) handleGetTransactionStatus201(req GetTransactionStatusRequest201) *GetTransactionStatusResponse201 {
	s.txQueueMu.Lock()
	queued := len(s.txQueue) > 0
	s.txQueueMu.Unlock()
	resp := &GetTransactionStatusResponse201{MessagesInQueue: queued}
	if req.TransactionId != "" {
		ongoing := false
		s.mu.RLock()
		for _, tx := range s.transactions {
			if tx.TxID201 == req.TransactionId {
				ongoing = true
			}
		}
		s.mu.RUnlock()
		resp.OngoingIndicator = &ongoing
	}
	return resp
}

// profileFrom201 turns a 2.0.1 profile into the charger's own (1.6) model.
// The charger follows the first schedule.
func profileFrom201(p ChargingProfile201) (ChargingProfile, bool) {
	if len(p.ChargingSchedule) == 0 {
		return ChargingProfile{}, false
	}
	sch := p.ChargingSchedule[0]
	periods := make([]ChargingSchedulePeriod, 0, len(sch.ChargingSchedulePeriod))
	for _, per := range sch.ChargingSchedulePeriod {
		periods = append(periods, ChargingSchedulePeriod{StartPeriod: per.StartPeriod, Limit: per.Limit, NumberPhases: per.NumberPhases})
	}
	purpose := p.ChargingProfilePurpose
	if purpose == chargingStationMaxProfile201 {
		purpose = chargePointMaxProfile16
	}
	return ChargingProfile{
		ChargingProfileId:      p.Id,
		StackLevel:             p.StackLevel,
		ChargingProfilePurpose: purpose,
		ChargingProfileKind:    p.ChargingProfileKind,
		RecurrencyKind:         p.RecurrencyKind,
		ValidFrom:              p.ValidFrom,
		ValidTo:                p.ValidTo,
		ChargingSchedule: ChargingSchedule{
			Duration:               sch.Duration,
			StartSchedule:          sch.StartSchedule,
			ChargingRateUnit:       sch.ChargingRateUnit,
			ChargingSchedulePeriod: periods,
			MinChargingRate:        sch.MinChargingRate,
		},
	}, true
}

func (s *Server) handleSetChargingProfile201(req SetChargingProfileRequest201) *StatusResponse201 {
	reject := &StatusResponse201{Status: "Rejected"}
	evse := req.EvseId
	s.mu.Lock()
	known := evse == 0 || (evse > 0 && s.connectors[evse] != nil)
	txID := ""
	tx := s.txOnConnectorLocked(evse)
	if tx != nil {
		txID = s.txID201Locked(tx)
	}
	s.mu.Unlock()
	if !known {
		return reject
	}
	purpose := req.ChargingProfile.ChargingProfilePurpose
	switch purpose {
	case chargingStationMaxProfile201:
		if evse != 0 {
			return reject
		}
	case "TxProfile":
		// A TxProfile belongs to a transaction on that EVSE.
		if evse == 0 || tx == nil {
			return reject
		}
		if id := req.ChargingProfile.TransactionId; id != "" && id != txID {
			return reject
		}
	case "TxDefaultProfile":
		// EVSE 0 sets it for every EVSE.
	default:
		return reject
	}
	profile, ok := profileFrom201(req.ChargingProfile)
	if !ok {
		return reject
	}
	apply := func() {
		// In 2.0.1 a profile replaces the one with its id, wherever it is.
		s.removeProfileID(profile.ChargingProfileId)
		s.applyChargingProfile(evse, &profile)
	}
	if !s.deferProfileChange(apply) {
		apply()
	}
	return &StatusResponse201{Status: "Accepted"}
}

func (s *Server) removeProfileID(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, sp := range s.chargingProfiles {
		if sp != nil && sp.Profile.ChargingProfileId == id {
			delete(s.chargingProfiles, key)
		}
	}
}

func (s *Server) handleClearChargingProfile201(req ClearChargingProfileRequest201) *StatusResponse201 {
	clear := ClearChargingProfileRequest{Id: req.ChargingProfileId}
	if c := req.ChargingProfileCriteria; c != nil {
		clear.ConnectorId = c.EvseId
		clear.ChargingProfilePurpose = c.ChargingProfilePurpose
		if clear.ChargingProfilePurpose == chargingStationMaxProfile201 {
			clear.ChargingProfilePurpose = chargePointMaxProfile16
		}
		clear.StackLevel = c.StackLevel
	}
	return &StatusResponse201{Status: s.handleClearChargingProfile(clear).Status}
}

func (s *Server) handleGetCompositeSchedule201(req GetCompositeScheduleRequest201) *GetCompositeScheduleResponse201 {
	r := s.handleGetCompositeSchedule(GetCompositeScheduleRequest{
		ConnectorId:      req.EvseId,
		Duration:         req.Duration,
		ChargingRateUnit: req.ChargingRateUnit,
	})
	if r.Status != "Accepted" || r.ChargingSchedule == nil {
		return &GetCompositeScheduleResponse201{Status: "Rejected"}
	}
	periods := make([]ChargingSchedulePeriod201, 0, len(r.ChargingSchedule.ChargingSchedulePeriod))
	for _, p := range r.ChargingSchedule.ChargingSchedulePeriod {
		periods = append(periods, ChargingSchedulePeriod201{StartPeriod: p.StartPeriod, Limit: p.Limit, NumberPhases: p.NumberPhases})
	}
	return &GetCompositeScheduleResponse201{
		Status: "Accepted",
		Schedule: &CompositeSchedule201{
			EvseId:                 req.EvseId,
			Duration:               req.Duration,
			ScheduleStart:          r.ScheduleStart,
			ChargingRateUnit:       r.ChargingSchedule.ChargingRateUnit,
			ChargingSchedulePeriod: periods,
		},
	}
}

// variable201 is one variable of the charger's device model: a fixed value,
// or a 1.6 configuration key, so both versions see one value.
type variable201 struct {
	component string
	name      string
	dataType  string
	value     string
	configKey string
}

var variables201 = []variable201{
	{component: "SmartChargingCtrlr", name: "Available", dataType: "boolean", value: "true"},
	{component: "SmartChargingCtrlr", name: "Enabled", dataType: "boolean", value: "true"},
	{component: "SmartChargingCtrlr", name: "RateUnit", dataType: "MemberList", value: "A,W"},
	{component: "SmartChargingCtrlr", name: "ProfileStackLevel", dataType: "integer", value: "99"},
	{component: "SmartChargingCtrlr", name: "PeriodsPerSchedule", dataType: "integer", value: "24"},
	{component: "SmartChargingCtrlr", name: "PhaseSwitchingSupported", dataType: "boolean", configKey: "ConnectorSwitch3to1PhaseSupported"},
	{component: "OCPPCommCtrlr", name: "HeartbeatInterval", dataType: "integer", configKey: "HeartbeatInterval"},
	{component: "SampledDataCtrlr", name: "TxUpdatedInterval", dataType: "integer", configKey: "MeterValueSampleInterval"},
	{component: "SampledDataCtrlr", name: "TxUpdatedMeasurands", dataType: "MemberList", value: "Energy.Active.Import.Register,Power.Active.Import,Current.Import,Current.Offered,Voltage"},
	{component: "AuthCtrlr", name: "AuthorizeRemoteStart", dataType: "boolean", value: "false"},
	{component: "TxCtrlr", name: "StopTxOnEVSideDisconnect", dataType: "boolean", value: "true"},
}

// writable201 are the variables a Central System may set: whole seconds.
var writable201 = map[string]bool{
	"HeartbeatInterval":        true,
	"MeterValueSampleInterval": true,
}

func findVariable201(component, name string) (variable201, string) {
	knownComponent := false
	for _, v := range variables201 {
		if v.component == component {
			knownComponent = true
			if v.name == name {
				return v, "Accepted"
			}
		}
	}
	if knownComponent {
		return variable201{}, "UnknownVariable"
	}
	return variable201{}, "UnknownComponent"
}

func (s *Server) variableValueLocked(v variable201) string {
	if v.configKey != "" {
		return s.configuration[v.configKey]
	}
	return v.value
}

func (s *Server) handleGetVariables201(req GetVariablesRequest201) *GetVariablesResponse201 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	resp := &GetVariablesResponse201{GetVariableResult: make([]GetVariableResult201, 0, len(req.GetVariableData))}
	for _, d := range req.GetVariableData {
		r := GetVariableResult201{Component: d.Component, Variable: d.Variable, AttributeType: d.AttributeType}
		v, status := findVariable201(d.Component.Name, d.Variable.Name)
		if status == "Accepted" && d.AttributeType != "" && d.AttributeType != "Actual" {
			status = "NotSupportedAttributeType"
		}
		r.AttributeStatus = status
		if status == "Accepted" {
			value := s.variableValueLocked(v)
			r.AttributeValue = &value
		}
		resp.GetVariableResult = append(resp.GetVariableResult, r)
	}
	return resp
}

func (s *Server) handleSetVariables201(req SetVariablesRequest201) *SetVariablesResponse201 {
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := &SetVariablesResponse201{SetVariableResult: make([]SetVariableResult201, 0, len(req.SetVariableData))}
	for _, d := range req.SetVariableData {
		r := SetVariableResult201{Component: d.Component, Variable: d.Variable, AttributeType: d.AttributeType}
		v, status := findVariable201(d.Component.Name, d.Variable.Name)
		switch {
		case status != "Accepted":
		case d.AttributeType != "" && d.AttributeType != "Actual":
			status = "NotSupportedAttributeType"
		case !writable201[v.configKey]:
			status = "Rejected"
		default:
			if n, err := strconv.Atoi(d.AttributeValue); err != nil || n <= 0 {
				status = "Rejected"
			} else {
				s.configuration[v.configKey] = strconv.Itoa(n)
			}
		}
		r.AttributeStatus = status
		resp.SetVariableResult = append(resp.SetVariableResult, r)
	}
	return resp
}

func (s *Server) handleGetBaseReport201(req GetBaseReportRequest201) *StatusResponse201 {
	switch req.ReportBase {
	case "ConfigurationInventory", "FullInventory", "SummaryInventory":
	default:
		return &StatusResponse201{Status: "NotSupported"}
	}
	s.mu.RLock()
	data := make([]ReportData201, 0, len(variables201))
	for _, v := range variables201 {
		mutability := "ReadOnly"
		if writable201[v.configKey] {
			mutability = "ReadWrite"
		}
		data = append(data, ReportData201{
			Component:               Component201{Name: v.component},
			Variable:                Variable201{Name: v.name},
			VariableAttribute:       []VariableAttribute201{{Type: "Actual", Value: s.variableValueLocked(v), Mutability: mutability}},
			VariableCharacteristics: &VariableCharacteristics201{DataType: v.dataType},
		})
	}
	s.mu.RUnlock()
	go s.sendRequest(ActionNotifyReport, NotifyReportRequest201{
		RequestId:   req.RequestId,
		GeneratedAt: FormatTimestamp(time.Now()),
		SeqNo:       0,
		ReportData:  data,
	})
	return &StatusResponse201{Status: "Accepted"}
}

func (s *Server) handleTriggerMessage201(req TriggerMessageRequest201) *StatusResponse201 {
	evse := 0
	if req.Evse != nil {
		evse = req.Evse.Id
		s.mu.RLock()
		known := s.connectors[evse] != nil && evse > 0
		s.mu.RUnlock()
		if !known {
			return &StatusResponse201{Status: "Rejected"}
		}
	}
	switch req.RequestedMessage {
	case "BootNotification":
		go s.sendBootNotification()
	case "Heartbeat":
		go s.sendRequest(ActionHeartbeat, HeartbeatRequest{})
	case "StatusNotification":
		go func() {
			s.mu.RLock()
			ids := make([]int, 0, len(s.connectors))
			statuses := map[int]string{}
			for id, c := range s.connectors {
				if id > 0 && (evse == 0 || id == evse) {
					ids = append(ids, id)
					statuses[id] = c.Status
				}
			}
			s.mu.RUnlock()
			sort.Ints(ids)
			for _, id := range ids {
				s.sendStatusNotification(id, statuses[id])
			}
		}()
	case "MeterValues":
		go s.sendMeterValues201(evse)
	case "TransactionEvent":
		go func() {
			for _, tx := range s.activeTransactions(evse) {
				s.sendTransactionUpdated(tx, "Trigger")
			}
		}()
	default:
		return &StatusResponse201{Status: "NotImplemented"}
	}
	return &StatusResponse201{Status: "Accepted"}
}

// sendMeterValues201 reports EVSEs' meters outside a transaction event.
func (s *Server) sendMeterValues201(evse int) {
	s.mu.RLock()
	ids := make([]int, 0, len(s.connectors))
	for id := range s.connectors {
		if id > 0 && (evse == 0 || id == evse) {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	reqs := make([]MeterValuesRequest201, 0, len(ids))
	for _, id := range ids {
		reqs = append(reqs, MeterValuesRequest201{
			EvseId: id,
			MeterValue: []MeterValue201{{
				Timestamp:    FormatTimestamp(time.Now()),
				SampledValue: s.samples201Locked(s.connectors[id], "Trigger"),
			}},
		})
	}
	s.mu.RUnlock()
	for _, r := range reqs {
		s.sendRequest(ActionMeterValues, r)
	}
}

func (s *Server) handleUnlockConnector201(req UnlockConnectorRequest201) *StatusResponse201 {
	s.mu.RLock()
	known := req.EvseId > 0 && req.ConnectorId == 1 && s.connectors[req.EvseId] != nil
	busy := s.txOnConnectorLocked(req.EvseId) != nil
	s.mu.RUnlock()
	switch {
	case !known:
		return &StatusResponse201{Status: "UnknownConnector"}
	case busy:
		// 2.0.1 stops a transaction with RequestStopTransaction, never by
		// unlocking its cable.
		return &StatusResponse201{Status: "OngoingAuthorizedTransaction"}
	}
	return &StatusResponse201{Status: s.handleUnlockConnector(UnlockConnectorRequest{ConnectorId: req.EvseId}).Status}
}
