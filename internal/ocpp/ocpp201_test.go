package ocpp

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"sync"
	"testing"
	"time"

	ocpp2 "github.com/lorenzodonini/ocpp-go/ocpp2.0.1"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/availability"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/meter"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/provisioning"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/remotecontrol"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/smartcharging"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/transactions"
	"github.com/lorenzodonini/ocpp-go/ocpp2.0.1/types"
)

// csms201 is a real OCPP 2.0.1 CSMS: ocpp-go, the library FTW's Central
// System is built on. It checks every request against the 2.0.1 schema
// and answers an invalid one with a CALLERROR instead of handing it on.
type csms201 struct {
	ocpp2.CSMS
	port int

	mu       sync.Mutex
	stations []string
	boots    []*provisioning.BootNotificationRequest
	reports  []*provisioning.NotifyReportRequest
	statuses []*availability.StatusNotificationRequest
	events   []*transactions.TransactionEventRequest
	meters   []*meter.MeterValuesRequest
}

func (c *csms201) OnBootNotification(id string, r *provisioning.BootNotificationRequest) (*provisioning.BootNotificationResponse, error) {
	c.mu.Lock()
	c.boots = append(c.boots, r)
	c.mu.Unlock()
	return provisioning.NewBootNotificationResponse(types.NewDateTime(time.Now()), 60, provisioning.RegistrationStatusAccepted), nil
}

func (c *csms201) OnNotifyReport(id string, r *provisioning.NotifyReportRequest) (*provisioning.NotifyReportResponse, error) {
	c.mu.Lock()
	c.reports = append(c.reports, r)
	c.mu.Unlock()
	return provisioning.NewNotifyReportResponse(), nil
}

func (c *csms201) OnHeartbeat(id string, r *availability.HeartbeatRequest) (*availability.HeartbeatResponse, error) {
	return availability.NewHeartbeatResponse(*types.NewDateTime(time.Now())), nil
}

func (c *csms201) OnStatusNotification(id string, r *availability.StatusNotificationRequest) (*availability.StatusNotificationResponse, error) {
	c.mu.Lock()
	c.statuses = append(c.statuses, r)
	c.mu.Unlock()
	return availability.NewStatusNotificationResponse(), nil
}

func (c *csms201) OnTransactionEvent(id string, r *transactions.TransactionEventRequest) (*transactions.TransactionEventResponse, error) {
	c.mu.Lock()
	c.events = append(c.events, r)
	c.mu.Unlock()
	return transactions.NewTransactionEventResponse(), nil
}

func (c *csms201) OnMeterValues(id string, r *meter.MeterValuesRequest) (*meter.MeterValuesResponse, error) {
	c.mu.Lock()
	c.meters = append(c.meters, r)
	c.mu.Unlock()
	return meter.NewMeterValuesResponse(), nil
}

func (c *csms201) eventsOf(typ transactions.TransactionEvent) []*transactions.TransactionEventRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*transactions.TransactionEventRequest
	for _, e := range c.events {
		if e.EventType == typ {
			out = append(out, e)
		}
	}
	return out
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func newCSMS201(t *testing.T, port int) *csms201 {
	t.Helper()
	c := &csms201{CSMS: ocpp2.NewCSMS(nil, nil), port: port}
	c.SetProvisioningHandler(c)
	c.SetAvailabilityHandler(c)
	c.SetTransactionsHandler(c)
	c.SetMeterHandler(c)
	c.SetNewChargingStationHandler(func(cs ocpp2.ChargingStationConnection) {
		c.mu.Lock()
		c.stations = append(c.stations, cs.ID())
		c.mu.Unlock()
	})
	go c.Start(port, "/ocpp/{ws}")
	t.Cleanup(c.Stop)
	// Start listens in the background; wait until it accepts.
	waitFor(t, "the CSMS to listen", 5*time.Second, func() bool {
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			conn.Close()
		}
		return err == nil
	})
	return c
}

// call runs one CSMS request and waits for the charger's answer.
func call[T any](t *testing.T, what string, send func(func(*T, error)) error) *T {
	t.Helper()
	type result struct {
		r   *T
		err error
	}
	ch := make(chan result, 1)
	if err := send(func(r *T, err error) { ch <- result{r, err} }); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("%s: %v", what, res.err)
		}
		return res.r
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no answer", what)
	}
	return nil
}

// callErrors collects the CALLERRORs the Central System sends: each is a
// request of the charger's it refused, most often as invalid.
func callErrors(s *Server) func() []string {
	var mu sync.Mutex
	var errs []string
	s.SetFrameLog(func(dir string, frame []byte) {
		var f []json.RawMessage
		if dir == "cs->cp" && json.Unmarshal(frame, &f) == nil && len(f) > 0 && string(f[0]) == "4" {
			mu.Lock()
			errs = append(errs, string(frame))
			mu.Unlock()
		}
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), errs...)
	}
}

func start201(t *testing.T, port int) *Server {
	t.Helper()
	s := NewServer(1, 0, "SimVendor", "SimModel", 1, 11)
	s.SetOCPPVersion("2.0.1")
	s.reconnectDelay = 100 * time.Millisecond
	s.SetOCPPURL(fmt.Sprintf("ws://127.0.0.1:%d/ocpp", port))
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	return s
}

func TestOCPP201AgainstOCPPGoCSMS(t *testing.T) {
	port := freePort(t)
	c := newCSMS201(t, port)
	s := start201(t, port)
	errs := callErrors(s)
	const id = "OCPPSIM01"

	waitFor(t, "a BootNotification", 5*time.Second, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.boots) > 0
	})
	c.mu.Lock()
	boot := c.boots[0]
	c.mu.Unlock()
	if boot.Reason != provisioning.BootReasonPowerUp || boot.ChargingStation.Model != "SimModel" || boot.ChargingStation.VendorName != "SimVendor" {
		t.Errorf("BootNotification = %+v", boot)
	}
	waitFor(t, "EVSE 1 reported Available", 5*time.Second, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, st := range c.statuses {
			if st.EvseID == 1 && st.ConnectorID == 1 && st.ConnectorStatus == availability.ConnectorStatusAvailable {
				return true
			}
		}
		return false
	})
	if got := s.GetState()["ocppSession"]; got != Version201 {
		t.Errorf("ocppSession = %v, want 2.0.1", got)
	}

	// FTW's smart-charging probe.
	vars := call(t, "GetVariables", func(cb func(*provisioning.GetVariablesResponse, error)) error {
		return c.GetVariables(id, cb, []provisioning.GetVariableData{{
			Component: types.Component{Name: "SmartChargingCtrlr"},
			Variable:  types.Variable{Name: "Available"},
		}, {
			Component: types.Component{Name: "NoSuchCtrlr"},
			Variable:  types.Variable{Name: "Available"},
		}})
	})
	if r := vars.GetVariableResult[0]; r.AttributeStatus != provisioning.GetVariableStatusAccepted || r.AttributeValue != "true" {
		t.Errorf("SmartChargingCtrlr.Available = %+v", r)
	}
	if r := vars.GetVariableResult[1]; r.AttributeStatus != provisioning.GetVariableStatusUnknownComponent {
		t.Errorf("unknown component = %+v", r)
	}

	// FTW's limit: a TxDefaultProfile on EVSE 0 in amperes.
	phases := 3
	period := types.NewChargingSchedulePeriod(0, 6)
	period.NumberPhases = &phases
	schedule := types.NewChargingSchedule(1, types.ChargingRateUnitAmperes, period)
	profile := types.NewChargingProfile(1, 0, types.ChargingProfilePurposeTxDefaultProfile, types.ChargingProfileKindRelative, []types.ChargingSchedule{*schedule})
	set := call(t, "SetChargingProfile", func(cb func(*smartcharging.SetChargingProfileResponse, error)) error {
		return c.SetChargingProfile(id, cb, 0, profile)
	})
	if set.Status != smartcharging.ChargingProfileStatusAccepted {
		t.Fatalf("SetChargingProfile = %v", set.Status)
	}
	if w := s.GetState()["effectivePowerW"].(float64); math.Abs(w-6*3*230) > 1 {
		t.Errorf("effective power = %.0f W, want %d", w, 6*3*230)
	}

	start := call(t, "RequestStartTransaction", func(cb func(*remotecontrol.RequestStartTransactionResponse, error)) error {
		return c.RequestStartTransaction(id, cb, 7, types.IdToken{IdToken: "TAG1", Type: types.IdTokenTypeCentral}, func(r *remotecontrol.RequestStartTransactionRequest) {
			one := 1
			r.EvseID = &one
		})
	})
	if start.Status != remotecontrol.RequestStartStopStatusAccepted {
		t.Fatalf("RequestStartTransaction = %v", start.Status)
	}
	waitFor(t, "a Started event", 5*time.Second, func() bool { return len(c.eventsOf(transactions.TransactionEventStarted)) > 0 })
	started := c.eventsOf(transactions.TransactionEventStarted)[0]
	if started.TriggerReason != transactions.TriggerReasonRemoteStart || started.TransactionInfo.RemoteStartID == nil || *started.TransactionInfo.RemoteStartID != 7 {
		t.Errorf("Started = %+v, %+v", started, started.TransactionInfo)
	}
	if started.Evse == nil || started.Evse.ID != 1 || started.IDToken == nil || started.IDToken.IdToken != "TAG1" {
		t.Errorf("Started names evse %+v, idToken %+v", started.Evse, started.IDToken)
	}
	txID := started.TransactionInfo.TransactionID

	trig := call(t, "TriggerMessage TransactionEvent", func(cb func(*remotecontrol.TriggerMessageResponse, error)) error {
		return c.TriggerMessage(id, cb, remotecontrol.MessageTriggerTransactionEvent)
	})
	if trig.Status != remotecontrol.TriggerMessageStatusAccepted {
		t.Fatalf("TriggerMessage = %v", trig.Status)
	}
	waitFor(t, "a triggered Updated event", 5*time.Second, func() bool {
		for _, e := range c.eventsOf(transactions.TransactionEventUpdated) {
			if e.TriggerReason == transactions.TriggerReasonTrigger && len(e.MeterValue) > 0 {
				return true
			}
		}
		return false
	})

	comp := call(t, "GetCompositeSchedule", func(cb func(*smartcharging.GetCompositeScheduleResponse, error)) error {
		return c.GetCompositeSchedule(id, cb, 60, 1, func(r *smartcharging.GetCompositeScheduleRequest) {
			r.ChargingRateUnit = types.ChargingRateUnitAmperes
		})
	})
	if comp.Status != smartcharging.GetCompositeScheduleStatusAccepted || comp.Schedule == nil {
		t.Fatalf("GetCompositeSchedule = %+v", comp)
	}

	stop := call(t, "RequestStopTransaction", func(cb func(*remotecontrol.RequestStopTransactionResponse, error)) error {
		return c.RequestStopTransaction(id, cb, txID)
	})
	if stop.Status != remotecontrol.RequestStartStopStatusAccepted {
		t.Fatalf("RequestStopTransaction = %v", stop.Status)
	}
	waitFor(t, "an Ended event", 5*time.Second, func() bool { return len(c.eventsOf(transactions.TransactionEventEnded)) > 0 })
	ended := c.eventsOf(transactions.TransactionEventEnded)[0]
	if ended.TransactionInfo.TransactionID != txID || ended.TransactionInfo.StoppedReason != transactions.ReasonRemote || ended.TriggerReason != transactions.TriggerReasonRemoteStop {
		t.Errorf("Ended = %+v, %+v", ended, ended.TransactionInfo)
	}

	// Every event of the transaction, numbered from 0 without a gap.
	c.mu.Lock()
	seq := 0
	for _, e := range c.events {
		if e.TransactionInfo.TransactionID != txID {
			continue
		}
		if e.SequenceNo != seq {
			t.Errorf("event %s seqNo = %d, want %d", e.EventType, e.SequenceNo, seq)
		}
		seq++
	}
	c.mu.Unlock()

	// FTW's identity probe, then a device-model report.
	boot2 := call(t, "TriggerMessage BootNotification", func(cb func(*remotecontrol.TriggerMessageResponse, error)) error {
		return c.TriggerMessage(id, cb, remotecontrol.MessageTriggerBootNotification)
	})
	if boot2.Status != remotecontrol.TriggerMessageStatusAccepted {
		t.Errorf("TriggerMessage BootNotification = %v", boot2.Status)
	}
	report := call(t, "GetBaseReport", func(cb func(*provisioning.GetBaseReportResponse, error)) error {
		return c.GetBaseReport(id, cb, 3, provisioning.ReportTypeFullInventory)
	})
	if report.Status != types.GenericDeviceModelStatusAccepted {
		t.Errorf("GetBaseReport = %v", report.Status)
	}
	waitFor(t, "a NotifyReport and a second boot", 5*time.Second, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.reports) > 0 && len(c.boots) > 1
	})

	if e := errs(); len(e) > 0 {
		t.Errorf("the CSMS refused %d frames: %v", len(e), e)
	}
}

// A session that runs while the CSMS is down reaches it once it is up,
// marked offline, in order.
func TestOCPP201QueuesTransactionOffline(t *testing.T) {
	port := freePort(t)
	s := start201(t, port) // nothing listens yet
	if err := s.SetValue("startCharging", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := s.SetValue("stopCharging", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	c := newCSMS201(t, port)
	errs := callErrors(s)
	waitFor(t, "the queued Ended event", 10*time.Second, func() bool { return len(c.eventsOf(transactions.TransactionEventEnded)) > 0 })

	started := c.eventsOf(transactions.TransactionEventStarted)
	ended := c.eventsOf(transactions.TransactionEventEnded)
	if len(started) != 1 || len(ended) != 1 {
		t.Fatalf("got %d Started, %d Ended", len(started), len(ended))
	}
	if !started[0].Offline || !ended[0].Offline {
		t.Errorf("offline flags: Started %v, Ended %v", started[0].Offline, ended[0].Offline)
	}
	if started[0].TransactionInfo.TransactionID != ended[0].TransactionInfo.TransactionID || ended[0].SequenceNo <= started[0].SequenceNo {
		t.Errorf("Started %+v / Ended %+v", started[0].TransactionInfo, ended[0].TransactionInfo)
	}
	if ended[0].TransactionInfo.StoppedReason != transactions.ReasonLocal {
		t.Errorf("stoppedReason = %v", ended[0].TransactionInfo.StoppedReason)
	}
	if e := errs(); len(e) > 0 {
		t.Errorf("the CSMS refused %d frames: %v", len(e), e)
	}
}

// A Central System that dials the charger picks the protocol.
func TestServerModeSpeaksWhatTheCSMSAsks(t *testing.T) {
	s := NewServer(1, 0, "V", "M", 1, 11)
	up := s.serverUpgrader()
	if len(up.Subprotocols) != 2 || up.Subprotocols[0] != "ocpp1.6" || up.Subprotocols[1] != "ocpp2.0.1" {
		t.Errorf("1.6 charger offers %v", up.Subprotocols)
	}
	s.SetOCPPVersion("2.0.1")
	if up := s.serverUpgrader(); up.Subprotocols[0] != "ocpp2.0.1" {
		t.Errorf("2.0.1 charger offers %v", up.Subprotocols)
	}
}

func TestStatusMapsTo201(t *testing.T) {
	for in, want := range map[string]string{
		StatusAvailable: "Available", StatusPreparing: "Occupied", StatusCharging: "Occupied",
		StatusSuspendedEV: "Occupied", StatusFinishing: "Occupied", StatusFaulted: "Faulted",
		StatusUnavailable: "Unavailable", StatusReserved: "Reserved",
	} {
		if got := connectorStatus201(in); got != want {
			t.Errorf("connectorStatus201(%s) = %s, want %s", in, got, want)
		}
	}
}
