# Alpaca focuser driver

A native [ASCOM Alpaca](https://ascom-standards.org/api/) focuser driver for the Pinefeat cef135 EF / EF-S lens controller. It is a single program for Linux, macOS and Windows. Astronomy software connects to it over the network, and it talks to the adapter over USB. It doesn't need the ASCOM Platform or the Windows driver in this repository.

## Use

1. Download the installer from the [release](https://github.com/pinefeat/cef135/releases) **Assets** section.
2. Connect the adapter and start the program.
3. Open <http://localhost:11111/setup>, choose the serial port and click **Connect**. The driver remembers the port for next time.
4. If this lens has never been calibrated, click **Calibrate**. The lens must be switched to AF.
5. In your astronomy software, search for Alpaca devices and choose _Pinefeat EF / EF-S Lens Controller_. If the search finds nothing, enter this computer's address and port 11111.

On Linux, your user may need permission to use serial ports. On Debian and Ubuntu: `sudo usermod -aG dialout $USER`, then log out and in again.

On macOS, each adapter has two names, such as `/dev/tty.usbmodem2101` and `/dev/cu.usbmodem2101`. They are the same device. The setup page lists only the `cu` name, which is the right one for this driver.

## Settings

You can change the settings on the setup page. They are saved in this file:

- Linux: `~/.config/pinefeat-cef135/config.json`
- macOS: `~/Library/Application Support/pinefeat-cef135/config.json`
- Windows: `%AppData%\pinefeat-cef135\config.json`

These command-line options take priority over the saved settings:

| Option | Meaning | Default |
|---|---|---|
| `-serial-port` | the adapter's serial port, e.g. `COM3` or `/dev/ttyACM0` | none |
| `-http-port` | port for Alpaca and the setup page | 11111 |
| `-discovery-port` | UDP port for Alpaca discovery; 0 turns it off | 32227 |
| `-bind` | IP address to listen on | all |
| `-config` | settings file to use | the file above |
| `-simulate` | use a simulated adapter instead of a serial port | |
| `-verbose` | log every request, not only commands | |

Alpaca has no passwords: anyone who can reach the program over the network can control the lens. To allow only programs on the same computer, use `-bind 127.0.0.1`.

To run two adapters on one computer, start the driver twice, each time with a different `-config` file and `-http-port`. Let the driver create each file rather than copying one.

## Behaviour

- Positions run from 0 to the maximum found by calibration. A move beyond either end stops at that end.
- The lens can settle one step away from its target. The driver then reports the target.
- The adapter can't stop a move, so `Halt` is not implemented. Nor are step size and temperature.
- Until the lens is calibrated, moving it or reading its position or maximum returns an error that says so. If it has an AF range switch, calibrate it again after changing that.
- The serial port is closed when the last client disconnects. If a program ended without disconnecting, use **Disconnect all** on the setup page.

Custom actions:

| Action | Parameters | Result |
|---|---|---|
| `Calibrate` | | `ok`; `IsMoving` is true until calibration ends |
| `GetApertureRange` | | f-numbers, e.g. `2.8-22.6` |
| `SetAperture` | an f-number, e.g. `8` or `5.6` (a point, never a comma) | `ok` |

## Development

Requires Go 1.26 or later.

```
make            # build into bin/
make test       # vet and test; no hardware needed
make release    # build for all platforms into bin/release/
```

Changes must pass both ConformU checks, `conformance` and `alpacaprotocol`. Use `-simulate` to run them without an adapter.

| Package | Contents |
|---|---|
| `cef` | [serial protocol](https://github.com/pinefeat/cef135/wiki/Serial-Interface-Protocol-Manual) and serial port |
| `focuser` | focuser behaviour, independent of HTTP |
| `alpaca` | device and management APIs, setup page, discovery |
| `config` | settings file |
| `sim` | simulated adapter |
