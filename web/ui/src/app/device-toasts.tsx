import { useEffect, useState } from "react";
import { subscribeDeviceOffline } from "../api/devices";
import type { Device } from "../api/devices";
import { IconButton } from "../ui/gr8r";
import { Ic } from "../ui/icons";
import "../styles/pages/devices.css";

interface ToastItem {
  key: string;
  id: string;
  name: string;
}

/* Shows one toast when a linked laptop transitions Online -> Offline
   (spec 95 REQ-MDV-097, MD·15). Never shows for coming online or path switch. */
export function DeviceToasts() {
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  useEffect(() => {
    const timers = new Map<string, number>();
    const unsub = subscribeDeviceOffline((device: Device) => {
      const key = `${device.id}-${Date.now()}`;
      setToasts((cur) => [
        ...cur.filter((t) => t.id !== device.id),
        { key, id: device.id, name: device.name },
      ]);
      const id = window.setTimeout(() => {
        setToasts((cur) => cur.filter((t) => t.key !== key));
        timers.delete(key);
      }, 6000);
      timers.set(key, id);
    });
    return () => {
      unsub();
      for (const id of timers.values()) {
        window.clearTimeout(id);
      }
      timers.clear();
    };
  }, []);

  if (toasts.length === 0) {
    return null;
  }

  return (
    <div className="mdv-toast-stack" role="status" aria-live="polite">
      {toasts.map((toast) => (
        <div key={toast.key} className="mdv-toast" data-testid="device-offline-toast">
          <div className="mdv-toast-body">
            <strong>{toast.name} is offline</strong>
            <span>Its agents, terminals and pages are hidden until it is back.</span>
          </div>
          <IconButton
            aria-label="Dismiss"
            onClick={() =>
              setToasts((cur) => cur.filter((t) => t.key !== toast.key))
            }
          >
            <Ic name="x" size={14} />
          </IconButton>
        </div>
      ))}
    </div>
  );
}
