# OCPP charger

The simulated charger speaks **OCPP 1.6J** (default) or **OCPP 2.0.1**. Pick
the version per charger: the **OCPP Version** field in the UI,
`"ocpp_version": "2.0.1"` on `POST /api/simulators/{id}/config` or in a
headless run's device. The charger asks for the WebSocket subprotocol
`ocpp1.6` or `ocpp2.0.1`. A connected charger whose version changes drops the
connection and dials again in the new one. In server mode it offers both and
speaks whichever the Central System picks.

Both versions drive one charger: the same connectors, car, phases, profiles,
offline queue and UI controls. Each connector is a 2.0.1 EVSE with one
connector (EVSE *n*, connector 1).

## What 2.0.1 sends

| Message | When |
|---|---|
| `BootNotification` (`reason: PowerUp`) | on connect and on `TriggerMessage` |
| `StatusNotification` | per EVSE: `Available`, `Occupied`, `Reserved`, `Unavailable`, `Faulted` |
| `TransactionEvent` `Started` | a session starts: `RemoteStart` with `remoteStartId`, or `Authorized` for a local one |
| `TransactionEvent` `Updated` | every `TxUpdatedInterval` (meter), on a charging-state change, on `TriggerMessage` |
| `TransactionEvent` `Ended` | with `stoppedReason`: `Remote`, `Local`, `EVDisconnected`, `Other` |
| `Heartbeat`, `MeterValues`, `NotifyReport` | on interval, on `TriggerMessage`, after `GetBaseReport` |

The charging station names its transactions and numbers each one's events
from `seqNo` 0. Events of a session that ran offline are queued and sent in
order with `offline: true` once a `BootNotification` is accepted.

## What 2.0.1 handles

`RequestStartTransaction`, `RequestStopTransaction`, `GetTransactionStatus`,
`SetChargingProfile`, `ClearChargingProfile`, `GetCompositeSchedule`,
`GetVariables`, `SetVariables`, `GetBaseReport`, `Reset`, `TriggerMessage`,
`ChangeAvailability`, `UnlockConnector`, `GetLocalListVersion`,
`SendLocalList`, `ClearCache`, `DataTransfer`. Anything else gets a
`NotImplemented` CALLERROR.

- **Charging profiles:** the charger follows a profile's first schedule.
  - `ChargingStationMaxProfile` goes on EVSE 0.
  - A `TxDefaultProfile` on EVSE 0 covers every EVSE; one on the EVSE comes
    first.
  - A `TxProfile` needs a transaction on its EVSE.
  - A profile replaces the one with its id.
- **Unlocking:** `UnlockConnector` during a transaction answers
  `OngoingAuthorizedTransaction`; 2.0.1 stops a session with
  `RequestStopTransaction`.

| Variable | Value |
|---|---|
| `SmartChargingCtrlr.Available`, `.Enabled` | `true` |
| `SmartChargingCtrlr.RateUnit` | `A,W` |
| `SmartChargingCtrlr.ProfileStackLevel`, `.PeriodsPerSchedule` | `99`, `24` |
| `SmartChargingCtrlr.PhaseSwitchingSupported` | the 1.6 key `ConnectorSwitch3to1PhaseSupported` |
| `OCPPCommCtrlr.HeartbeatInterval` | read-write; the 1.6 key `HeartbeatInterval` |
| `SampledDataCtrlr.TxUpdatedInterval` | read-write; the 1.6 key `MeterValueSampleInterval` |
| `SampledDataCtrlr.TxUpdatedMeasurands` | energy, power, current, offered current, voltage |
| `AuthCtrlr.AuthorizeRemoteStart` | `false` |
| `TxCtrlr.StopTxOnEVSideDisconnect` | `true` |

`internal/ocpp/ocpp201_test.go` runs the charger against
[ocpp-go](https://github.com/lorenzodonini/ocpp-go)'s 2.0.1 CSMS. That is the
library FTW's Central System is built on, and it refuses any message that
breaks the 2.0.1 schema.
