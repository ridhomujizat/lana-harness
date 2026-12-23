import { useEffect, useState } from "react";
import {
  declinePairing,
  formatFingerprint,
  getPairing,
  subscribeDeviceEvents,
} from "../api/devices";
import type { PairRequest } from "../api/devices";
import { Badge, Button, Modal } from "../ui/gr8r";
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

/* Global incoming pairing dialog. Shows over any signed-in Lana page when
   another laptop requests manual pairing. */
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
      <div className="mdv-row-meta" style={{ marginBottom: 6 }}>
        <Badge tone="gray">
          {request.from_lan ? "Local network (LAN)" : "Tailscale"}
        </Badge>
        {request.from_host ? <span>{request.from_host}</span> : null}
        {request.from_login ? <span>· {request.from_login}</span> : null}
      </div>
      <p className="mdv-help" style={{ marginTop: 8 }}>
        Type this code on {request.from_name} to pair the two laptops. After
        pairing, shared memory syncs by itself. Terminals, chats and tools wait
        until you click Connect.
      </p>
      <div className="mdv-pair-code" data-testid="pairing-code">
        {formatCode(request.code)}
      </div>
      {request.from_lan && request.target_cert_sha256 ? (
        <div className="mdv-fingerprint-box" data-testid="pairing-target-fingerprint">
          <span className="mdv-fingerprint-label">
            Verify this laptop&apos;s certificate fingerprint matches on {request.from_name}
          </span>
          <code>{formatFingerprint(request.target_cert_sha256)}</code>
        </div>
      ) : null}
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
