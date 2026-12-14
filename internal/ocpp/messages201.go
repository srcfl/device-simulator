package ocpp

// OCPP 2.0.1 messages. The framing (OCPP-J CALL, CALLRESULT, CALLERROR) is
// the same as 1.6; the payloads differ. Only what the simulated charging
// station sends or handles is here.

// Protocol versions, as the WebSocket subprotocol names them.
const (
	Version16  = "1.6"
	Version201 = "2.0.1"
)

// Subprotocol returns the WebSocket subprotocol of an OCPP version.
func Subprotocol(version string) string {
	if version == Version201 {
		return "ocpp2.0.1"
	}
	return "ocpp1.6"
}

// NormalizeVersion maps what a user or saved config says to a version this
// charger speaks: "2.0.1" or "ocpp2.0.1" is 2.0.1, anything else 1.6.
func NormalizeVersion(v string) string {
	switch v {
	case Version201, "ocpp2.0.1", "201", "2.0":
		return Version201
	}
	return Version16
}

// Actions only OCPP 2.0.1 has. The others keep their 1.6 names.
const (
	ActionTransactionEvent        = "TransactionEvent"
	ActionRequestStartTransaction = "RequestStartTransaction"
	ActionRequestStopTransaction  = "RequestStopTransaction"
	ActionGetVariables            = "GetVariables"
	ActionSetVariables            = "SetVariables"
	ActionGetBaseReport           = "GetBaseReport"
	ActionNotifyReport            = "NotifyReport"
	ActionGetTransactionStatus    = "GetTransactionStatus"
)

const (
	chargingStationMaxProfile201 = "ChargingStationMaxProfile"
	chargePointMaxProfile16      = "ChargePointMaxProfile"
	connectorStatusOccupied201   = "Occupied"
	transactionEventStarted201   = "Started"
	transactionEventUpdated201   = "Updated"
	transactionEventEnded201     = "Ended"
)

// ChargingStation201 is BootNotification's chargingStation.
type ChargingStation201 struct {
	SerialNumber    string `json:"serialNumber,omitempty"`
	Model           string `json:"model"`
	VendorName      string `json:"vendorName"`
	FirmwareVersion string `json:"firmwareVersion,omitempty"`
}

// BootNotificationRequest201 is a 2.0.1 BootNotificationRequest. Its answer
// has the 1.6 shape: status, currentTime, interval.
type BootNotificationRequest201 struct {
	Reason          string             `json:"reason"`
	ChargingStation ChargingStation201 `json:"chargingStation"`
}

// StatusNotificationRequest201 reports one connector of one EVSE.
type StatusNotificationRequest201 struct {
	Timestamp       string `json:"timestamp"`
	ConnectorStatus string `json:"connectorStatus"`
	EvseId          int    `json:"evseId"`
	ConnectorId     int    `json:"connectorId"`
}

// EVSE201 names an EVSE and, optionally, one of its connectors.
type EVSE201 struct {
	Id          int  `json:"id"`
	ConnectorId *int `json:"connectorId,omitempty"`
}

// UnitOfMeasure201 is a sampled value's unit.
type UnitOfMeasure201 struct {
	Unit       string `json:"unit,omitempty"`
	Multiplier int    `json:"multiplier,omitempty"`
}

// SampledValue201 carries its value as a number, unlike 1.6's string.
type SampledValue201 struct {
	Value         float64           `json:"value"`
	Context       string            `json:"context,omitempty"`
	Measurand     string            `json:"measurand,omitempty"`
	Phase         string            `json:"phase,omitempty"`
	Location      string            `json:"location,omitempty"`
	UnitOfMeasure *UnitOfMeasure201 `json:"unitOfMeasure,omitempty"`
}

// MeterValue201 is a set of samples taken at one time.
type MeterValue201 struct {
	Timestamp    string            `json:"timestamp"`
	SampledValue []SampledValue201 `json:"sampledValue"`
}

// MeterValuesRequest201 reports samples outside a transaction.
type MeterValuesRequest201 struct {
	EvseId     int             `json:"evseId"`
	MeterValue []MeterValue201 `json:"meterValue"`
}

// IdToken201 identifies who or what authorised a transaction.
type IdToken201 struct {
	IdToken string `json:"idToken"`
	Type    string `json:"type"`
}

// TransactionInfo201 is TransactionEvent's transactionInfo.
type TransactionInfo201 struct {
	TransactionId string `json:"transactionId"`
	ChargingState string `json:"chargingState,omitempty"`
	StoppedReason string `json:"stoppedReason,omitempty"`
	RemoteStartId *int   `json:"remoteStartId,omitempty"`
}

// TransactionEventRequest201 replaces 1.6's StartTransaction,
// StopTransaction and MeterValues inside a transaction.
type TransactionEventRequest201 struct {
	EventType       string             `json:"eventType"`
	Timestamp       string             `json:"timestamp"`
	TriggerReason   string             `json:"triggerReason"`
	SeqNo           int                `json:"seqNo"`
	Offline         bool               `json:"offline,omitempty"`
	TransactionInfo TransactionInfo201 `json:"transactionInfo"`
	IdToken         *IdToken201        `json:"idToken,omitempty"`
	Evse            *EVSE201           `json:"evse,omitempty"`
	MeterValue      []MeterValue201    `json:"meterValue,omitempty"`
}

// RequestStartTransactionRequest201 replaces RemoteStartTransaction.
type RequestStartTransactionRequest201 struct {
	EvseId          *int                `json:"evseId,omitempty"`
	RemoteStartId   int                 `json:"remoteStartId"`
	IdToken         IdToken201          `json:"idToken"`
	ChargingProfile *ChargingProfile201 `json:"chargingProfile,omitempty"`
}

// RequestStartTransactionResponse201 answers it.
type RequestStartTransactionResponse201 struct {
	Status        string `json:"status"`
	TransactionId string `json:"transactionId,omitempty"`
}

// RequestStopTransactionRequest201 replaces RemoteStopTransaction.
type RequestStopTransactionRequest201 struct {
	TransactionId string `json:"transactionId"`
}

// GetTransactionStatusRequest201 asks whether a transaction is ongoing.
type GetTransactionStatusRequest201 struct {
	TransactionId string `json:"transactionId,omitempty"`
}

// GetTransactionStatusResponse201 answers it.
type GetTransactionStatusResponse201 struct {
	OngoingIndicator *bool `json:"ongoingIndicator,omitempty"`
	MessagesInQueue  bool  `json:"messagesInQueue"`
}

// StatusResponse201 is the answer of every request whose answer is only a
// status.
type StatusResponse201 struct {
	Status string `json:"status"`
}

// ChargingSchedulePeriod201 is one period of a schedule.
type ChargingSchedulePeriod201 struct {
	StartPeriod  int64   `json:"startPeriod"`
	Limit        float64 `json:"limit"`
	NumberPhases *int    `json:"numberPhases,omitempty"`
	PhaseToUse   *int    `json:"phaseToUse,omitempty"`
}

// ChargingSchedule201 carries an id, unlike 1.6's schedule.
type ChargingSchedule201 struct {
	Id                     int                         `json:"id"`
	StartSchedule          string                      `json:"startSchedule,omitempty"`
	Duration               *int64                      `json:"duration,omitempty"`
	ChargingRateUnit       string                      `json:"chargingRateUnit"`
	ChargingSchedulePeriod []ChargingSchedulePeriod201 `json:"chargingSchedulePeriod"`
	MinChargingRate        *float64                    `json:"minChargingRate,omitempty"`
}

// ChargingProfile201 holds one to three schedules; the charger follows the
// first.
type ChargingProfile201 struct {
	Id                     int64                 `json:"id"`
	StackLevel             int                   `json:"stackLevel"`
	ChargingProfilePurpose string                `json:"chargingProfilePurpose"`
	ChargingProfileKind    string                `json:"chargingProfileKind"`
	RecurrencyKind         string                `json:"recurrencyKind,omitempty"`
	ValidFrom              string                `json:"validFrom,omitempty"`
	ValidTo                string                `json:"validTo,omitempty"`
	TransactionId          string                `json:"transactionId,omitempty"`
	ChargingSchedule       []ChargingSchedule201 `json:"chargingSchedule"`
}

// SetChargingProfileRequest201 names an EVSE where 1.6 names a connector.
type SetChargingProfileRequest201 struct {
	EvseId          int                `json:"evseId"`
	ChargingProfile ChargingProfile201 `json:"chargingProfile"`
}

// ClearChargingProfileCriteria201 selects the profiles to clear.
type ClearChargingProfileCriteria201 struct {
	EvseId                 *int   `json:"evseId,omitempty"`
	ChargingProfilePurpose string `json:"chargingProfilePurpose,omitempty"`
	StackLevel             *int   `json:"stackLevel,omitempty"`
}

// ClearChargingProfileRequest201 clears by id or by criteria.
type ClearChargingProfileRequest201 struct {
	ChargingProfileId       *int64                           `json:"chargingProfileId,omitempty"`
	ChargingProfileCriteria *ClearChargingProfileCriteria201 `json:"chargingProfileCriteria,omitempty"`
}

// GetCompositeScheduleRequest201 asks for one EVSE's schedule.
type GetCompositeScheduleRequest201 struct {
	Duration         int    `json:"duration"`
	ChargingRateUnit string `json:"chargingRateUnit,omitempty"`
	EvseId           int    `json:"evseId"`
}

// CompositeSchedule201 is the schedule the charger will follow.
type CompositeSchedule201 struct {
	EvseId                 int                         `json:"evseId"`
	Duration               int                         `json:"duration"`
	ScheduleStart          string                      `json:"scheduleStart"`
	ChargingRateUnit       string                      `json:"chargingRateUnit"`
	ChargingSchedulePeriod []ChargingSchedulePeriod201 `json:"chargingSchedulePeriod"`
}

// GetCompositeScheduleResponse201 answers it.
type GetCompositeScheduleResponse201 struct {
	Status   string                `json:"status"`
	Schedule *CompositeSchedule201 `json:"schedule,omitempty"`
}

// Component201 is a device-model component, optionally on one EVSE.
type Component201 struct {
	Name     string   `json:"name"`
	Instance string   `json:"instance,omitempty"`
	Evse     *EVSE201 `json:"evse,omitempty"`
}

// Variable201 is a device-model variable.
type Variable201 struct {
	Name     string `json:"name"`
	Instance string `json:"instance,omitempty"`
}

// GetVariableData201 is one variable GetVariables asks for.
type GetVariableData201 struct {
	AttributeType string       `json:"attributeType,omitempty"`
	Component     Component201 `json:"component"`
	Variable      Variable201  `json:"variable"`
}

// GetVariablesRequest201 asks for variables.
type GetVariablesRequest201 struct {
	GetVariableData []GetVariableData201 `json:"getVariableData"`
}

// GetVariableResult201 answers one of them.
type GetVariableResult201 struct {
	AttributeStatus string       `json:"attributeStatus"`
	AttributeType   string       `json:"attributeType,omitempty"`
	AttributeValue  *string      `json:"attributeValue,omitempty"`
	Component       Component201 `json:"component"`
	Variable        Variable201  `json:"variable"`
}

// GetVariablesResponse201 answers GetVariables.
type GetVariablesResponse201 struct {
	GetVariableResult []GetVariableResult201 `json:"getVariableResult"`
}

// SetVariableData201 is one variable SetVariables sets.
type SetVariableData201 struct {
	AttributeType  string       `json:"attributeType,omitempty"`
	AttributeValue string       `json:"attributeValue"`
	Component      Component201 `json:"component"`
	Variable       Variable201  `json:"variable"`
}

// SetVariablesRequest201 sets variables.
type SetVariablesRequest201 struct {
	SetVariableData []SetVariableData201 `json:"setVariableData"`
}

// SetVariableResult201 answers one of them.
type SetVariableResult201 struct {
	AttributeType   string       `json:"attributeType,omitempty"`
	AttributeStatus string       `json:"attributeStatus"`
	Component       Component201 `json:"component"`
	Variable        Variable201  `json:"variable"`
}

// SetVariablesResponse201 answers SetVariables.
type SetVariablesResponse201 struct {
	SetVariableResult []SetVariableResult201 `json:"setVariableResult"`
}

// GetBaseReportRequest201 asks for a NotifyReport of the device model.
type GetBaseReportRequest201 struct {
	RequestId  int    `json:"requestId"`
	ReportBase string `json:"reportBase"`
}

// VariableAttribute201 is one attribute of a reported variable.
type VariableAttribute201 struct {
	Type       string `json:"type,omitempty"`
	Value      string `json:"value,omitempty"`
	Mutability string `json:"mutability,omitempty"`
}

// VariableCharacteristics201 says what a reported variable holds.
type VariableCharacteristics201 struct {
	DataType           string `json:"dataType"`
	SupportsMonitoring bool   `json:"supportsMonitoring"`
	ValuesList         string `json:"valuesList,omitempty"`
}

// ReportData201 is one variable in a NotifyReport.
type ReportData201 struct {
	Component               Component201                `json:"component"`
	Variable                Variable201                 `json:"variable"`
	VariableAttribute       []VariableAttribute201      `json:"variableAttribute"`
	VariableCharacteristics *VariableCharacteristics201 `json:"variableCharacteristics,omitempty"`
}

// NotifyReportRequest201 reports the device model.
type NotifyReportRequest201 struct {
	RequestId   int             `json:"requestId"`
	GeneratedAt string          `json:"generatedAt"`
	Tbc         bool            `json:"tbc,omitempty"`
	SeqNo       int             `json:"seqNo"`
	ReportData  []ReportData201 `json:"reportData,omitempty"`
}

// ResetRequest201 is Immediate or OnIdle.
type ResetRequest201 struct {
	Type   string `json:"type"`
	EvseId *int   `json:"evseId,omitempty"`
}

// TriggerMessageRequest201 names the message and, optionally, an EVSE.
type TriggerMessageRequest201 struct {
	RequestedMessage string   `json:"requestedMessage"`
	Evse             *EVSE201 `json:"evse,omitempty"`
}

// ChangeAvailabilityRequest201 targets the station or one EVSE.
type ChangeAvailabilityRequest201 struct {
	OperationalStatus string   `json:"operationalStatus"`
	Evse              *EVSE201 `json:"evse,omitempty"`
}

// UnlockConnectorRequest201 names an EVSE and its connector.
type UnlockConnectorRequest201 struct {
	EvseId      int `json:"evseId"`
	ConnectorId int `json:"connectorId"`
}

// GetLocalListVersionResponse201 answers GetLocalListVersion.
type GetLocalListVersionResponse201 struct {
	VersionNumber int `json:"versionNumber"`
}
