/* eslint-disable react-hooks/set-state-in-effect -- loads on mount like the other settings pages. */
import { useCallback, useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  cancelLink,
  connectDevice,
  disconnectDevice,
  formatFingerprint,
  formatLastSeen,
  getDevices,
  putDeviceSettings,
  sendLinkCode,
  setLANPairing,
  startLink,
  subscribeDeviceEvents,
  unlinkDevice,
  updateDeviceAddress,
  updateSelfDeviceName,
} from "../api/devices";
import type {
  Device,
  DeviceConnection,
  DevicesState,
} from "../api/devices";
import {
  Badge,
  Button,
  IconButton,
  Input,
  Menu,
  MenuItem,
  Modal,
  Skeleton,
  Toggle,
} from "../ui/gr8r";
import { MemorySyncPanel } from "./settings-memory-sync";
import { Alert, SettingsPanel, SettingsTabs } from "./settings-pages";
import "../styles/pages/devices.css";

function formatCountdown(expiresAt: string | undefined, now: number): string {
  if (!expiresAt) return "";
  const ms = Math.max(0, new Date(expiresAt).getTime() - now);
  const totalSec = Math.ceil(ms / 1000);
  const min = Math.floor(totalSec / 60);
  const sec = totalSec % 60;
  return `${min}:${String(sec).padStart(2, "0")}`;
}

function connectionLabel(conn: DeviceConnection): string {
  return conn === "lan" ? "LAN" : "Tailscale";
}

function peerAddress(peer: Device): string {
  return peer.connection === "lan" ? peer.lan_addr || "" : peer.host || "";
}

function PeerMenu({
  name,
  onEdit,
  onUnlink,
}: {
  name: string;
  onEdit: () => void;
  onUnlink: () => void;
}) {
  const [open, setOpen] = useState(false);
  const anchorRef = useRef<HTMLSpanElement>(null);
  const pick = (action: () => void) => () => {
    setOpen(false);
    action();
  };
  return (
    <span className="settings-rowmenu" ref={anchorRef}>
      <IconButton
        icon="ellipsis"
        label={`More actions for ${name}`}
        aria-expanded={open}
        onClick={() => setOpen(true)}
      />
      <Menu anchorRef={anchorRef} open={open} onClose={() => setOpen(false)}>
        <MenuItem icon="pencil" onClick={pick(onEdit)}>
          Edit address
        </MenuItem>
        <MenuItem icon="x" danger onClick={pick(onUnlink)}>
          Unlink
        </MenuItem>
      </Menu>
    </span>
  );
}

/* Settings › Devices — manual pairing & explicit Connect/Disconnect. */
export function SettingsDevicesPage() {
  const [state, setState] = useState<DevicesState | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [savingToggle, setSavingToggle] = useState(false);

  // Explicit Allow LAN pairing (5-min window)
  const [lanBusy, setLanBusy] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  // Per-peer Connect / Disconnect in-flight state
  const [busyPeerId, setBusyPeerId] = useState<string | null>(null);

  // Manual Add laptop modal
  const [addOpen, setAddOpen] = useState(false);
  const [addConn, setAddConn] = useState<DeviceConnection>("tailscale");
  const [addAddr, setAddAddr] = useState("");
  const [addBusy, setAddBusy] = useState(false);
  const [addError, setAddError] = useState<string | null>(null);

  // Outgoing pairing code & fingerprint modal
  const [pairReq, setPairReq] = useState<{
    requestId: string;
    peerName: string;
    connection: DeviceConnection;
    address: string;
    certSha256?: string;
    expiresAt: string;
  } | null>(null);
  const [code, setCode] = useState("");
  const [pairError, setPairError] = useState<string | null>(null);
  const [pairBusy, setPairBusy] = useState(false);

  // Edit address modal
  const [editTarget, setEditTarget] = useState<Device | null>(null);
  const [editAddr, setEditAddr] = useState("");
  const [editBusy, setEditBusy] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  // Rename this device modal
  const [renameOpen, setRenameOpen] = useState(false);
  const [renameValue, setRenameValue] = useState("");
  const [renameBusy, setRenameBusy] = useState(false);
  const [renameError, setRenameError] = useState<string | null>(null);

  // Unlink confirmation
  const [unlinkTarget, setUnlinkTarget] = useState<Device | null>(null);
  const [unlinkBusy, setUnlinkBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const next = await getDevices();
      setState(next);
      setError(null);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    let needsResync = false;
    const unsubscribe = subscribeDeviceEvents({
      onOpen() {
        if (needsResync) {
          needsResync = false;
          void load();
        }
      },
      onError() {
        needsResync = true;
      },
      onStatus(ev) {
        setState((cur) => {
          if (!cur) return cur;
          return {
            ...cur,
            peers: cur.peers.map((p) =>
              p.id === ev.id
                ? {
                    ...p,
                    name: ev.name !== undefined && ev.name !== "" ? ev.name : p.name,
                    host: ev.host !== undefined ? ev.host : p.host,
                    lan_addr: ev.lan_addr !== undefined ? ev.lan_addr : p.lan_addr,
                    connected: ev.connected ?? ev.status === "online",
                    status: ev.status,
                    last_seen: ev.last_seen ?? p.last_seen,
                    version: ev.version ?? p.version,
                    features: ev.features ?? p.features,
                    missing: ev.missing ?? p.missing,
                    counts:
                      ev.status === "online" ? ev.counts ?? p.counts : undefined,
                    connection: ev.connection ?? p.connection,
                    unlinked_remotely: ev.unlinked_remotely,
                  }
                : p
            ),
          };
        });
      },
      onLinked(peer) {
        setState((cur) => {
          if (!cur) return cur;
          const exists = cur.peers.some((p) => p.id === peer.id);
          return {
            ...cur,
            peers: exists
              ? cur.peers.map((p) => (p.id === peer.id ? peer : p))
              : [...cur.peers, peer],
          };
        });
      },
      onUnlinked(id) {
        setState((cur) => {
          if (!cur) return cur;
          return { ...cur, peers: cur.peers.filter((p) => p.id !== id) };
        });
      },
      onLANPairing(lp) {
        setState((cur) => (cur ? { ...cur, lan_pairing: lp } : cur));
      },
    });
    return () => unsubscribe();
  }, [load]);

  const lanPairingActive = Boolean(state?.lan_pairing?.active);
  useEffect(() => {
    if (!lanPairingActive) return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [lanPairingActive]);

  const openAddModal = () => {
    setAddConn("tailscale");
    setAddAddr("");
    setAddError(null);
    setAddOpen(true);
  };

  const handleToggleLANPairing = async (enable: boolean) => {
    setLanBusy(true);
    setError(null);
    try {
      const res = await setLANPairing(enable);
      setNow(Date.now());
      setState((cur) =>
        cur
          ? {
              ...cur,
              lan_pairing: res,
              self: {
                ...cur.self,
                lan_addrs: res.lan_addrs ?? cur.self.lan_addrs,
                lan_port: res.lan_port ?? cur.self.lan_port,
                cert_sha256: res.cert_sha256 ?? cur.self.cert_sha256,
              },
            }
          : cur
      );
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLanBusy(false);
    }
  };

  const handleStartAdd = async (e: FormEvent) => {
    e.preventDefault();
    const addr = addAddr.trim();
    if (!addr) {
      setAddError(
        addConn === "lan"
          ? "Enter the other laptop's LAN address, e.g. 192.168.1.20:18301."
          : "Enter the other laptop's Tailscale address, e.g. nixos.example.ts.net."
      );
      return;
    }
    setAddBusy(true);
    setAddError(null);
    try {
      const res = await startLink({ connection: addConn, address: addr });
      setAddOpen(false);
      setCode("");
      setPairError(null);
      setPairReq({
        requestId: res.request_id,
        peerName: res.peer_name || addr,
        connection: res.connection || addConn,
        address: res.address || addr,
        certSha256: res.cert_sha256,
        expiresAt: res.expires_at,
      });
    } catch (err) {
      setAddError(errorMessage(err));
    } finally {
      setAddBusy(false);
    }
  };

  const handleSubmitCode = async (e: FormEvent) => {
    e.preventDefault();
    if (!pairReq) return;
    const clean = code.replace(/\D/g, "");
    if (clean.length !== 6) {
      setPairError("Enter the 6-digit code shown on the other laptop.");
      return;
    }
    setPairBusy(true);
    setPairError(null);
    try {
      const res = await sendLinkCode(pairReq.requestId, clean);
      setPairReq(null);
      setCode("");
      setState((cur) => {
        if (!cur) return cur;
        const exists = cur.peers.some((p) => p.id === res.peer.id);
        return {
          ...cur,
          peers: exists
            ? cur.peers.map((p) => (p.id === res.peer.id ? res.peer : p))
            : [...cur.peers, res.peer],
        };
      });
    } catch (err) {
      if (err instanceof ApiError) {
        setPairError(err.message);
      } else {
        setPairError(errorMessage(err));
      }
    } finally {
      setPairBusy(false);
    }
  };

  const handleCancelPair = async () => {
    if (pairReq) {
      try {
        await cancelLink(pairReq.requestId);
      } catch {
        /* best effort */
      }
    }
    setPairReq(null);
    setCode("");
    setPairError(null);
  };

  const handleConnect = async (peer: Device) => {
    setBusyPeerId(peer.id);
    setError(null);
    try {
      const updated = await connectDevice(peer.id);
      setState((cur) =>
        cur
          ? {
              ...cur,
              peers: cur.peers.map((p) =>
                p.id === peer.id ? { ...p, ...updated } : p
              ),
            }
          : cur
      );
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusyPeerId(null);
    }
  };

  const handleDisconnect = async (peer: Device) => {
    setBusyPeerId(peer.id);
    setError(null);
    try {
      const updated = await disconnectDevice(peer.id);
      setState((cur) =>
        cur
          ? {
              ...cur,
              peers: cur.peers.map((p) =>
                p.id === peer.id ? { ...p, ...updated } : p
              ),
            }
          : cur
      );
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusyPeerId(null);
    }
  };

  const openEditAddress = (peer: Device) => {
    setEditTarget(peer);
    setEditAddr(peerAddress(peer));
    setEditError(null);
  };

  const handleSaveAddress = async (e: FormEvent) => {
    e.preventDefault();
    if (!editTarget) return;
    const addr = editAddr.trim();
    if (!addr) {
      setEditError("Address is required.");
      return;
    }
    setEditBusy(true);
    setEditError(null);
    try {
      const updated = await updateDeviceAddress(editTarget.id, {
        connection: editTarget.connection,
        address: addr,
      });
      setState((cur) =>
        cur
          ? {
              ...cur,
              peers: cur.peers.map((p) =>
                p.id === editTarget.id ? { ...p, ...updated } : p
              ),
            }
          : cur
      );
      setEditTarget(null);
    } catch (err) {
      setEditError(errorMessage(err));
    } finally {
      setEditBusy(false);
    }
  };

  const openRenameSelf = () => {
    setRenameValue(state?.self.name || "");
    setRenameError(null);
    setRenameOpen(true);
  };

  const handleSaveRenameSelf = async (e: FormEvent) => {
    e.preventDefault();
    const nextName = renameValue.trim();
    if (!nextName) {
      setRenameError("Device name is required.");
      return;
    }
    setRenameBusy(true);
    setRenameError(null);
    try {
      const updated = await updateSelfDeviceName(nextName);
      setState((cur) => (cur ? { ...cur, self: { ...cur.self, ...updated } } : cur));
      setRenameOpen(false);
    } catch (err) {
      setRenameError(errorMessage(err));
    } finally {
      setRenameBusy(false);
    }
  };

  const handleToggle = async (
    key: "use_linked" | "allow_inbound",
    value: boolean
  ) => {
    if (!state) return;
    setSavingToggle(true);
    try {
      const next = await putDeviceSettings({ [key]: value });
      setState((cur) => (cur ? { ...cur, settings: next } : cur));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setSavingToggle(false);
    }
  };

  const confirmUnlink = async () => {
    if (!unlinkTarget) return;
    setUnlinkBusy(true);
    try {
      await unlinkDevice(unlinkTarget.id);
      const id = unlinkTarget.id;
      setUnlinkTarget(null);
      setState((cur) =>
        cur ? { ...cur, peers: cur.peers.filter((p) => p.id !== id) } : cur
      );
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setUnlinkBusy(false);
    }
  };

  const selfLanPort = state?.self.lan_port || 18301;
  const selfLanAddrs = (state?.self.lan_addrs ?? []).map(
    (ip) => `${ip}:${selfLanPort}`
  );
  const selfFingerprint = formatFingerprint(state?.self.cert_sha256);

  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="devices" />
      <SettingsPanel
        active="devices"
        title="Devices"
        description={
          <>
            Add laptops by Tailscale or LAN address. Shared memory syncs with
            every linked laptop by itself. Click Connect to use a laptop&apos;s
            terminals, chats and tools.
          </>
        }
      >
        {error ? <Alert tone="danger" message={error} /> : null}

        {loading || !state ? (
          <Skeleton height={140} />
        ) : (
          <>
            <section className="sblock" aria-labelledby="mdv-self-title">
              <div className="settings-card-head">
                <div>
                  <h2 id="mdv-self-title">This laptop</h2>
                </div>
              </div>
              <div className="mdv-list">
                <div className="mdv-row">
                  <div className="mdv-row-main">
                    <div className="mdv-row-title">
                      <span>{state.self.name || "This laptop"}</span>
                      <Badge tone="gray">This laptop</Badge>
                    </div>
                    <div className="mdv-row-meta">
                      <span>
                        {state.self.host || "No Tailscale host"} · Lana{" "}
                        {state.self.version}
                      </span>
                    </div>
                  </div>
                  <div className="mdv-row-actions">
                    <Button
                      variant="secondary"
                      onClick={openRenameSelf}
                    >
                      Rename
                    </Button>
                    {lanPairingActive ? (
                      <Button
                        variant="secondary"
                        disabled={lanBusy}
                        onClick={() => void handleToggleLANPairing(false)}
                      >
                        Stop LAN pairing
                      </Button>
                    ) : (
                      <Button
                        variant="secondary"
                        disabled={lanBusy}
                        onClick={() => void handleToggleLANPairing(true)}
                      >
                        Allow LAN pairing
                      </Button>
                    )}
                  </div>
                </div>

                {lanPairingActive ? (
                  <div className="mdv-row mdv-lan-window">
                    <div className="mdv-row-main">
                      <div className="mdv-row-title">
                        <Badge tone="amber">
                          LAN pairing open ·{" "}
                          {formatCountdown(state.lan_pairing?.expires_at, now)}
                        </Badge>
                      </div>
                      <p className="mdv-help">
                        Enter this address on the other laptop, then verify the
                        certificate fingerprint matches before confirming the
                        6-digit code.
                      </p>
                      {selfLanAddrs.length > 0 ? (
                        <div className="mdv-lan-details">
                          <span>LAN address:</span>
                          <code>{selfLanAddrs.join(", ")}</code>
                        </div>
                      ) : (
                        <p className="mdv-help">
                          Port {selfLanPort} is listening on this laptop.
                        </p>
                      )}
                      {selfFingerprint ? (
                        <div className="mdv-fingerprint-box">
                          <span className="mdv-fingerprint-label">
                            Certificate fingerprint (SHA-256)
                          </span>
                          <code>{selfFingerprint}</code>
                        </div>
                      ) : null}
                    </div>
                  </div>
                ) : (
                  <div className="mdv-row">
                    <p className="mdv-help">
                      LAN port {selfLanPort} never broadcasts on Wi-Fi. Click{" "}
                      <strong>Allow LAN pairing</strong> to open it for 5
                      minutes when pairing or connecting over a local network.
                      It also stays open, for shared memory only, while a laptop
                      is linked over LAN and shared memory sync is on.
                    </p>
                  </div>
                )}
              </div>
            </section>

            <section className="sblock" aria-labelledby="mdv-linked-title">
              <div className="settings-card-head">
                <div>
                  <h2 id="mdv-linked-title">Linked laptops</h2>
                  <p>
                    Paired laptops are remembered here. Connect one to use its
                    terminals, chats and tools.
                  </p>
                </div>
                <Button variant="primary" size="sm" onClick={openAddModal}>
                  + Add laptop
                </Button>
              </div>
              <div className="mdv-list">
                {state.peers.length === 0 ? (
                  <div className="mdv-row">
                    <p className="mdv-help">
                      No laptops paired yet. Click <strong>+ Add laptop</strong>{" "}
                      to pair one by Tailscale or LAN address.
                    </p>
                  </div>
                ) : (
                  state.peers.map((peer) => {
                    const isOnline = peer.status === "online";
                    const isBusy = busyPeerId === peer.id;
                    const lastSeenText = formatLastSeen(peer.last_seen);
                    const hasMissing =
                      Array.isArray(peer.missing) && peer.missing.length > 0;
                    const addr = peerAddress(peer);
                    return (
                      <div key={peer.id} className="mdv-row">
                        <div className="mdv-row-main">
                          <div className="mdv-row-title">
                            <span>{peer.name}</span>
                            <Badge tone="gray">
                              {connectionLabel(peer.connection)}
                            </Badge>
                            {hasMissing ? (
                              <Badge tone="amber">
                                Older Lana
                                {peer.version ? ` · ${peer.version}` : ""}
                              </Badge>
                            ) : null}
                          </div>
                          <div className="mdv-row-meta">
                            {isOnline ? (
                              <Badge tone="green">Connected</Badge>
                            ) : (
                              <Badge tone="gray">
                                {peer.unlinked_remotely
                                  ? "Unlinked on the other laptop"
                                  : "Disconnected"}
                              </Badge>
                            )}
                            {addr ? <span>{addr}</span> : null}
                            {isOnline && peer.counts ? (
                              <span>
                                · {peer.counts.agents} agents ·{" "}
                                {peer.counts.spaces} spaces
                              </span>
                            ) : !isOnline && lastSeenText ? (
                              <span>· last seen {lastSeenText}</span>
                            ) : null}
                          </div>
                          {hasMissing ? (
                            <div className="mdv-older-banner">
                              <strong>Update Lana on {peer.name}</strong>
                              <span>
                                Chats and terminals work. Some features stay
                                hidden until it updates.
                              </span>
                              <code>
                                On NixOS: nix flake update lana &amp;&amp; sudo
                                nixos-rebuild switch
                              </code>
                            </div>
                          ) : null}
                        </div>

                        <div className="mdv-row-actions">
                          {isOnline ? (
                            <Button
                              variant="secondary"
                              disabled={isBusy}
                              onClick={() => void handleDisconnect(peer)}
                            >
                              {isBusy ? "Disconnecting…" : "Disconnect"}
                            </Button>
                          ) : (
                            <Button
                              variant="secondary"
                              disabled={isBusy}
                              onClick={() => void handleConnect(peer)}
                            >
                              {isBusy ? "Connecting…" : "Connect"}
                            </Button>
                          )}

                          <PeerMenu
                            name={peer.name}
                            onEdit={() => openEditAddress(peer)}
                            onUnlink={() => setUnlinkTarget(peer)}
                          />
                        </div>
                      </div>
                    );
                  })
                )}
              </div>
            </section>

            {state.peers.length > 0 ? <MemorySyncPanel /> : null}

            <section className="sblock" aria-labelledby="mdv-knowledge-title">
              <div className="settings-card-head">
                <div>
                  <h2 id="mdv-knowledge-title">Knowledge and agent memory</h2>
                  <p>
                    Each laptop keeps its own. Only shared memory is copied.
                  </p>
                </div>
              </div>
              <p className="mdv-help settings-card-body">
                While a linked laptop is connected, its knowledge shows in
                Knowledge with a laptop label, and agents here can read it.
                Pages stay on the laptop they belong to. Agent memory stays with
                the agent.
              </p>
            </section>

            <section className="sblock" aria-labelledby="mdv-tools-title">
              <div className="settings-card-head">
                <div>
                  <h2 id="mdv-tools-title">Tools on linked laptops</h2>
                  <p>
                    Agents on this laptop can run the terminal, files and MCP
                    servers of a connected laptop.
                  </p>
                </div>
              </div>
              <div className="mdv-list">
                <div className="mdv-row mdv-toggle-row">
                  <div className="mdv-toggle-text">
                    <strong>Let agents use linked laptops</strong>
                    <span>
                      No approval step. The hardline rules of the other laptop
                      still block dangerous commands.
                    </span>
                  </div>
                  <Toggle
                    checked={state.settings.use_linked}
                    disabled={savingToggle}
                    aria-label="Let agents use linked laptops"
                    onChange={(v) => void handleToggle("use_linked", v)}
                  />
                </div>
                <div className="mdv-row mdv-toggle-row">
                  <div className="mdv-toggle-text">
                    <strong>
                      Let linked laptops&apos; agents use this laptop
                    </strong>
                    <span>
                      Turn off to keep this laptop&apos;s terminal, files and
                      MCP to itself.
                    </span>
                  </div>
                  <Toggle
                    checked={state.settings.allow_inbound}
                    disabled={savingToggle}
                    aria-label="Let linked laptops' agents use this laptop"
                    onChange={(v) => void handleToggle("allow_inbound", v)}
                  />
                </div>
              </div>
            </section>
          </>
        )}
      </SettingsPanel>

      {/* Manual Add laptop modal */}
      {addOpen ? (
        <Modal
          title="Add laptop"
          onClose={() => setAddOpen(false)}
          footer={
            <>
              <span className="sp" />
              <Button
                type="button"
                variant="secondary"
                disabled={addBusy}
                onClick={() => setAddOpen(false)}
              >
                Cancel
              </Button>
              <Button
                type="submit"
                form="mdv-add-form"
                variant="primary"
                disabled={addBusy || !addAddr.trim()}
              >
                {addBusy ? "Checking…" : "Continue"}
              </Button>
            </>
          }
        >
          <form
            id="mdv-add-form"
            className="settings-dialog-form"
            onSubmit={handleStartAdd}
          >
            <div className="mdv-field-group">
              <span className="mdv-field-label">Connection</span>
              <div className="mdv-radio-group" role="radiogroup" aria-label="Connection">
                <label className="mdv-radio-option">
                  <input
                    type="radio"
                    name="mdv-connection"
                    value="tailscale"
                    checked={addConn === "tailscale"}
                    onChange={() => {
                      setAddConn("tailscale");
                      setAddError(null);
                    }}
                  />
                  <span>Tailscale (Recommended)</span>
                </label>
                <label className="mdv-radio-option">
                  <input
                    type="radio"
                    name="mdv-connection"
                    value="lan"
                    checked={addConn === "lan"}
                    onChange={() => {
                      setAddConn("lan");
                      setAddError(null);
                    }}
                  />
                  <span>Local network (LAN)</span>
                </label>
              </div>
            </div>

            <div className="mdv-field-group">
              <label className="mdv-field-label" htmlFor="mdv-add-address">
                Address
              </label>
              <Input
                id="mdv-add-address"
                aria-label="Address"
                placeholder={
                  addConn === "lan"
                    ? "192.168.1.20:18301"
                    : "nixos.example.ts.net"
                }
                value={addAddr}
                onChange={(e) => setAddAddr(e.target.value)}
                autoFocus
              />
              {addConn === "lan" ? (
                <p className="mdv-help">
                  On the other laptop, open <strong>Settings → Devices</strong>{" "}
                  and click <strong>Allow LAN pairing</strong> first (active for
                  5 minutes).
                </p>
              ) : (
                <p className="mdv-help">
                  Both laptops must be signed into the same Tailscale account
                  with Lana running.
                </p>
              )}
            </div>

            {addError ? (
              <Alert tone="danger" message={addError} />
            ) : null}

          </form>
        </Modal>
      ) : null}

      {/* Enter 6-digit pairing code & verify fingerprint */}
      {pairReq ? (
        <Modal
          title={`Enter the code from ${pairReq.peerName}`}
          onClose={() => void handleCancelPair()}
          footer={
            <>
              <span className="sp" />
              <Button
                type="button"
                variant="secondary"
                onClick={() => void handleCancelPair()}
              >
                Cancel
              </Button>
              <Button
                type="submit"
                form="mdv-code-form"
                variant="primary"
                disabled={pairBusy}
              >
                Link laptops
              </Button>
            </>
          }
        >
          <form
            id="mdv-code-form"
            className="settings-dialog-form"
            onSubmit={handleSubmitCode}
          >
            <div className="mdv-row-meta">
              <Badge tone="gray">{connectionLabel(pairReq.connection)}</Badge>
              <span>{pairReq.address}</span>
            </div>
            <p className="mdv-help">
              Lana on {pairReq.peerName} now shows a 6-digit code. Type it here
              to pair the two laptops.
            </p>
            {pairReq.connection === "lan" && pairReq.certSha256 ? (
              <div
                className="mdv-fingerprint-box"
                data-testid="pair-peer-fingerprint"
              >
                <span className="mdv-fingerprint-label">
                  Verify this certificate fingerprint matches on {pairReq.peerName}
                </span>
                <code>{formatFingerprint(pairReq.certSha256)}</code>
              </div>
            ) : null}
            <Input
              className="mdv-code-input"
              aria-label="6-digit pairing code"
              inputMode="numeric"
              maxLength={7}
              placeholder="000000"
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
            {pairError ? (
              <Alert tone="danger" message={pairError} />
            ) : null}
            <p className="mdv-help">
              The code expires in 5 minutes. 5 wrong tries cancel the request.
            </p>
          </form>
        </Modal>
      ) : null}

      {/* Edit address modal */}
      {editTarget ? (
        <Modal
          title={`Edit address for ${editTarget.name}`}
          onClose={() => setEditTarget(null)}
          footer={
            <>
              <span className="sp" />
              <Button
                type="button"
                variant="secondary"
                disabled={editBusy}
                onClick={() => setEditTarget(null)}
              >
                Cancel
              </Button>
              <Button
                type="submit"
                form="mdv-edit-form"
                variant="primary"
                disabled={editBusy || !editAddr.trim()}
              >
                {editBusy ? "Saving…" : "Save"}
              </Button>
            </>
          }
        >
          <form
            id="mdv-edit-form"
            className="settings-dialog-form"
            onSubmit={handleSaveAddress}
          >
            <div className="mdv-row-meta">
              <Badge tone="gray">{connectionLabel(editTarget.connection)}</Badge>
            </div>
            <div className="mdv-field-group">
              <label className="mdv-field-label" htmlFor="mdv-edit-address">
                Address
              </label>
              <Input
                id="mdv-edit-address"
                aria-label="Updated address"
                placeholder={
                  editTarget.connection === "lan"
                    ? "192.168.1.20:18301"
                    : "nixos.example.ts.net"
                }
                value={editAddr}
                onChange={(e) => setEditAddr(e.target.value)}
                autoFocus
              />
              <p className="mdv-help">
                Saving a new address disconnects this laptop until you click
                Connect again.
              </p>
            </div>
            {editError ? (
              <Alert tone="danger" message={editError} />
            ) : null}
          </form>
        </Modal>
      ) : null}

      {/* Rename this device modal */}
      {renameOpen ? (
        <Modal
          title="Rename this device"
          onClose={() => setRenameOpen(false)}
          footer={
            <>
              <span className="sp" />
              <Button
                type="button"
                variant="secondary"
                disabled={renameBusy}
                onClick={() => setRenameOpen(false)}
              >
                Cancel
              </Button>
              <Button
                type="submit"
                form="mdv-rename-form"
                variant="primary"
                disabled={renameBusy || !renameValue.trim()}
              >
                {renameBusy ? "Saving…" : "Save"}
              </Button>
            </>
          }
        >
          <form
            id="mdv-rename-form"
            className="settings-dialog-form"
            onSubmit={handleSaveRenameSelf}
          >
            <div className="mdv-field-group">
              <label className="mdv-field-label" htmlFor="mdv-self-name">
                Device name
              </label>
              <Input
                id="mdv-self-name"
                aria-label="Device name"
                placeholder="MacBook"
                value={renameValue}
                onChange={(e) => setRenameValue(e.target.value)}
                autoFocus
              />
              <p className="mdv-help">
                Linked laptops show this name when referencing this device.
              </p>
            </div>
            {renameError ? (
              <Alert tone="danger" message={renameError} />
            ) : null}
          </form>
        </Modal>
      ) : null}

      {/* Unlink confirmation */}
      {unlinkTarget ? (
        <Modal
          title={`Unlink ${unlinkTarget.name}?`}
          onClose={() => setUnlinkTarget(null)}
          footer={
            <>
              <span className="sp" />
              <Button variant="secondary" onClick={() => setUnlinkTarget(null)}>
                Cancel
              </Button>
              <Button
                variant="danger"
                disabled={unlinkBusy}
                onClick={() => void confirmUnlink()}
              >
                Unlink
              </Button>
            </>
          }
        >
          <p className="mdv-help">
            This removes the link immediately. Its agents, terminals and
            knowledge will be hidden here, and its secret will be refused on
            both laptops.
          </p>
        </Modal>
      ) : null}
    </main>
  );
}
