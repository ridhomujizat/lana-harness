import { useEffect, useState } from "react";
import { errorMessage } from "../api/client";
import { connectDevice, subscribeDeviceOffline, useOnlineDevices } from "../api/devices";
import type { Device } from "../api/devices";
import { Button, IconButton } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import "../styles/pages/devices.css";

/* Shows one toast when a linked laptop transitions Online -> Offline
   (spec 95 REQ-MDV-097, MD·15). Never shows for coming online or path switch.
   Lana does not reconnect by itself, so the toast stays until the owner closes
   it, and offers Reconnect. */
export function DeviceToasts() {
  const [offline, setOffline] = useState<Device[]>([]);

  useEffect(
    () =>
      subscribeDeviceOffline((device) =>
        setOffline((cur) => [...cur.filter((d) => d.id !== device.id), device])
      ),
    []
  );

  return (
    <div className="mdv-toast-stack" role="status" aria-live="polite">
      {offline.map((device) => (
        <DeviceToast
          key={device.id}
          device={device}
          onClose={() => setOffline((cur) => cur.filter((d) => d.id !== device.id))}
        />
      ))}
    </div>
  );
}

function DeviceToast({ device, onClose }: { device: Device; onClose: () => void }) {
  const online = useOnlineDevices().some((d) => d.id === device.id);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const reconnect = async () => {
    setBusy(true);
    setError("");
    try {
      /* The devices stream then reports it online. */
      await connectDevice(device.id);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="mdv-toast" data-testid="device-offline-toast">
      <div className="mdv-toast-body">
        <strong>
          {device.name} is {online ? "back online" : "offline"}
        </strong>
        {online ? null : (
          <>
            <span>{error || "Its agents, terminals and pages are hidden until you reconnect."}</span>
            <Button size="sm" variant="primary" loading={busy} disabled={busy} onClick={() => void reconnect()}>
              Reconnect
            </Button>
          </>
        )}
      </div>
      <IconButton aria-label="Dismiss" onClick={onClose}>
        <Ic name="x" size={14} />
      </IconButton>
    </div>
  );
}
