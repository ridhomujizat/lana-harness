import { useEffect, useState } from "react";
import {
  declinePairing,
  getPairing,
  subscribeDeviceEvents,
} from "../api/devices";
import type { PairRequest } from "../api/devices";
import { Button, Modal } from "../ui/gr8r";
import "../styles/pages/devices.css";

function formatCode(code: string): string {
  const clean = code.replace(/\D/g, "");
  if (clean.length === 6) {
    return `${clean.slice(0, 3)} ${clean.slice(3)}`;
  }
  return code;
}

function formatRemaining(expiresAt: string, now: number): string {
  const ms = Math.max(0, new Date(expiresAt).getTime() - now);
  const totalSec = Math.ceil(ms / 1000);
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${min}:${String(sec).padStart(2, "0")}`;
}

/* Global incoming pairing dialog (spec 95 MD·3 right, REQ-MDV-013). Shows over
   any signed-in Lana page when another laptop starts pairing. */
export function PairingDialog() {
  const [request, setRequest] = useState<PairRequest | null>(null);
  const [busy, setBusy] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    let active = true;
    getPairing()
      .then((res) => {
        if (active && Array.isArray(res?.requests) && res.requests.length > 0) {
          setRequest(res.requests[0] ?? null);
        }
      })
      .catch(() => {});

    const unsubscribe = subscribeDeviceEvents({
      onPairing(req) {
        setRequest(req);
      },
      onPairingClosed(ev) {
        setRequest((cur) => (cur && cur.id === ev.id ? null : cur));
      },
    });
    return () => {
      active = false;
      unsubscribe();
    };
  }, []);

  useEffect(() => {
    if (!request) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [request]);

  if (!request) {
    return null;
  }

  const handleDecline = async () => {
    setBusy(true);
    try {
      await declinePairing(request.id);
      setRequest(null);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title={`${request.from_name} wants to link`}
      onClose={handleDecline}
    >
      <p className="mdv-help">
        {request.from_host}
        {request.from_login ? ` · ${request.from_login}` : ""}
      </p>
      <p className="mdv-help" style={{ marginTop: 8 }}>
        Type this code on {request.from_name}. After linking, each laptop can
        see the other&apos;s agents and Workbench, and its agents can use this
        laptop&apos;s terminal, files and MCP.
      </p>
      <div className="mdv-pair-code" data-testid="pairing-code">
        {formatCode(request.code)}
      </div>
      <div className="mdv-pair-expiry">
        Expires in {formatRemaining(request.expires_at, now)}
      </div>
      <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
        <Button variant="secondary" disabled={busy} onClick={handleDecline}>
          Don&apos;t link
        </Button>
      </div>
    </Modal>
  );
}
