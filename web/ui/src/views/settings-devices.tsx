/* eslint-disable react-hooks/set-state-in-effect -- loads on mount like the other settings pages. */
import { useCallback, useEffect, useState } from "react";
import type { FormEvent } from "react";
import { ApiError, errorMessage } from "../api/client";
import {
  cancelLink,
  discoverDevices,
  getDevices,
  putDeviceSettings,
  sendLinkCode,
  setConnection,
  startLink,
  subscribeDeviceEvents,
  unlinkDevice,
} from "../api/devices";
import type {
  Device,
  DeviceConnection,
  DevicesState,
  DiscoveredDevice,
} from "../api/devices";
import {
  Badge,
  Button,
  Input,
  Modal,
  Select,
  Skeleton,
  Toggle,
} from "../ui/gr8r";
import { Alert, SettingsPanel, SettingsTabs } from "./settings-pages";
import "../styles/pages/devices.css";

const CONNECTION_OPTIONS = [
  { value: "auto", label: "Auto" },
  { value: "lan", label: "Home network only" },
  { value: "tailscale", label: "Tailscale only" },
];

const CONNECTION_HELP: Record<DeviceConnection, string> = {
  auto: "Connection: Auto uses the home network when both laptops are on it, and Tailscale when they are apart.",
  lan: "Connection: Home network only. Only when both are on the same network. Works without Tailscale.",
  tailscale: "Connection: Tailscale only. Always through Tailscale, at home too.",
};

function formatLastSeen(iso?: string): string {
  if (!iso) return "";
  const ms = Date.now() - new Date(iso).getTime();
  if (!Number.isFinite(ms) || ms < 0) return "";
  const min = Math.floor(ms / 60000);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  const hrs = Math.floor(min / 60);
  if (hrs < 24) return `${hrs} h ago`;
  return new Date(iso).toLocaleDateString();
}

function formatLinkedDate(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

/* Settings › Devices (spec 95 MD·1, MD·2, MD·3 left, MD·9 banner, MD·14). */
export function SettingsDevicesPage() {
  const [state, setState] = useState<DevicesState | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [savingToggle, setSavingToggle] = useState(false);

  // Discover dialog (MD·2)
  const [discoverOpen, setDiscoverOpen] = useState(false);
  const [discovering, setDiscovering] = useState(false);
  const [discovered, setDiscovered] = useState<DiscoveredDevice[]>([]);
  const [discoverError, setDiscoverError] = useState<string | null>(null);

  // Outgoing pairing dialog (MD·3 left)
  const [pairReq, setPairReq] = useState<{
    requestId: string;
    peerName: string;
    expiresAt: string;
  } | null>(null);
  const [code, setCode] = useState("");
  const [pairError, setPairError] = useState<string | null>(null);
  const [pairBusy, setPairBusy] = useState(false);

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
    const unsubscribe = subscribeDeviceEvents({
      onStatus(ev) {
        setState((cur) => {
          if (!cur) return cur;
          return {
            ...cur,
            peers: cur.peers.map((p) =>
              p.id === ev.id
                ? {
                    ...p,
                    status: ev.status,
                    last_seen: ev.last_seen ?? p.last_seen,
                    version: ev.version ?? p.version,
                    features: ev.features ?? p.features,
                    missing: ev.missing ?? p.missing,
                    counts: ev.status === "online" ? ev.counts ?? p.counts : undefined,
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
    });
    return () => unsubscribe();
  }, [load]);

  const runDiscover = useCallback(async () => {
    setDiscovering(true);
    setDiscoverError(null);
    try {
      const res = await discoverDevices();
      setDiscovered(Array.isArray(res?.devices) ? res.devices : []);
    } catch (err) {
      setDiscoverError(errorMessage(err));
    } finally {
      setDiscovering(false);
    }
  }, []);

  const openDiscover = () => {
    setDiscoverOpen(true);
    void runDiscover();
  };

  const handleStartLink = async (dev: DiscoveredDevice) => {
    setDiscoverError(null);
    try {
      const target = dev.lan_addr
        ? { lan_addr: dev.lan_addr, host: dev.host }
        : { host: dev.host };
      const res = await startLink(target);
      setDiscoverOpen(false);
      setCode("");
      setPairError(null);
      setPairReq({
        requestId: res.request_id,
        peerName: res.peer_name || dev.name,
        expiresAt: res.expires_at,
      });
    } catch (err) {
      setDiscoverError(errorMessage(err));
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
        if (err.code === "pair_expired" || err.code === "pair_cancelled") {
          setPairError(err.message);
        } else {
          setPairError(err.message);
        }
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

  const handleConnectionChange = async (id: string, value: string) => {
    const mode = value as DeviceConnection;
    try {
      const updated = await setConnection(id, mode);
      setState((cur) =>
        cur
          ? {
              ...cur,
              peers: cur.peers.map((p) => (p.id === id ? { ...p, ...updated } : p)),
            }
          : cur
      );
    } catch (err) {
      setError(errorMessage(err));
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

  const onNetwork = discovered.filter(
    (d) => d.via?.includes("lan") || Boolean(d.lan_addr)
  );
  const onTailscale = discovered.filter(
    (d) => !(d.via?.includes("lan") || Boolean(d.lan_addr))
  );

  return (
    <main id="main" className="page settings-page">
      <SettingsTabs active="devices" />
      <div className="mdv-page">
        <div
          style={{
            display: "flex",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 16,
            flexWrap: "wrap",
          }}
        >
          <div>
            <h1 style={{ margin: 0, fontSize: 20 }}>Devices</h1>
            <p className="mdv-help" style={{ marginTop: 4 }}>
              Laptops that share agents, Workbench and knowledge with this one.
            </p>
          </div>
          <Button variant="primary" onClick={openDiscover}>
            Link a laptop
          </Button>
        </div>

        {error ? <Alert tone="danger" message={error} /> : null}

        {loading || !state ? (
          <Skeleton height={140} />
        ) : (
          <>
            {!state.tailscale.running ? (
              <Alert
                tone="warn"
                message="Tailscale is not running on this laptop. You can still link laptops on the same home network."
              />
            ) : null}

            <SettingsPanel
              active="devices"
              title="Linked laptops"
              description="Laptops that share agents, Workbench and knowledge with this one. They connect on the same network or over Tailscale."
            >
              <div className="mdv-list">
                <div className="mdv-row">
                  <div className="mdv-row-main">
                    <div className="mdv-row-title">
                      <span>{state.self.name || "This laptop"}</span>
                      <Badge tone="gray">This laptop</Badge>
                    </div>
                    <div className="mdv-row-meta">
                      <span>
                        {state.self.host || "local"} · Lana {state.self.version}
                      </span>
                    </div>
                  </div>
                </div>

                {state.peers.map((peer) => {
                  const lastSeenText = formatLastSeen(peer.last_seen);
                  const linkedText = formatLinkedDate(peer.linked_at);
                  const hasMissing =
                    Array.isArray(peer.missing) && peer.missing.length > 0;
                  const connMode: DeviceConnection = peer.connection || "auto";
                  return (
                    <div key={peer.id} className="mdv-row">
                      <div className="mdv-row-main">
                        <div className="mdv-row-title">
                          <span>{peer.name}</span>
                          {peer.status === "online" ? (
                            <Badge tone="green">Online</Badge>
                          ) : (
                            <Badge tone="gray">
                              {peer.unlinked_remotely
                                ? "Unlinked on the other laptop"
                                : lastSeenText
                                  ? `Offline · last seen ${lastSeenText}`
                                  : "Offline"}
                            </Badge>
                          )}
                          {hasMissing ? (
                            <Badge tone="amber">
                              Older Lana{peer.version ? ` · ${peer.version}` : ""}
                            </Badge>
                          ) : null}
                        </div>
                        <div className="mdv-row-meta">
                          <span>
                            {peer.host || "Home network"}
                            {peer.version ? ` · Lana ${peer.version}` : ""}
                            {linkedText ? ` · linked ${linkedText}` : ""}
                          </span>
                          {peer.status === "online" && peer.counts ? (
                            <span>
                              · {peer.counts.agents} agents · {peer.counts.spaces} spaces
                            </span>
                          ) : null}
                        </div>
                        <p className="mdv-help" style={{ marginTop: 4 }}>
                          {CONNECTION_HELP[connMode]}
                        </p>
                        {hasMissing ? (
                          <div className="mdv-older-banner">
                            <strong>Update Lana on {peer.name}</strong>
                            <span>
                              Chats and terminals work. Some features stay hidden
                              until it updates.
                            </span>
                            <code>
                              On NixOS: nix flake update lana &amp;&amp; sudo nixos-rebuild switch
                            </code>
                          </div>
                        ) : null}
                      </div>
                      <div className="mdv-row-actions">
                        <div className="mdv-conn-select">
                          <span>Connection</span>
                          <Select
                            aria-label={`Connection for ${peer.name}`}
                            value={connMode}
                            options={CONNECTION_OPTIONS}
                            onChange={(val) =>
                              void handleConnectionChange(peer.id, val)
                            }
                          />
                        </div>
                        <Button
                          variant="secondary"
                          onClick={() => setUnlinkTarget(peer)}
                        >
                          Unlink
                        </Button>
                      </div>
                    </div>
                  );
                })}
              </div>
            </SettingsPanel>

            <SettingsPanel
              active="devices"
              title="Knowledge and memory"
              description="Each laptop keeps its own, as today."
            >
              <p className="mdv-help">
                While a linked laptop is online, its knowledge shows in Knowledge
                with a laptop label, and agents here can read it. Pages stay on
                the laptop they belong to. Agent memory stays with the agent.
              </p>
            </SettingsPanel>

            <SettingsPanel
              active="devices"
              title="Tools on linked laptops"
              description="Agents on this laptop can run the terminal, files and MCP servers of a linked laptop."
            >
              <div className="mdv-toggles">
                <div className="mdv-toggle-row">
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
                <div className="mdv-toggle-row">
                  <div className="mdv-toggle-text">
                    <strong>Let linked laptops&apos; agents use this laptop</strong>
                    <span>
                      Turn off to keep this laptop&apos;s terminal, files and MCP
                      to itself.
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
            </SettingsPanel>
          </>
        )}
      </div>

      {/* MD·2: Link a laptop dialog */}
      {discoverOpen ? (
      <Modal
        title="Link a laptop"
        onClose={() => setDiscoverOpen(false)}
      >
        <p className="mdv-help">
          Pick a laptop that runs Lana. You confirm with a code shown on that
          laptop.
        </p>
        <p className="mdv-help" style={{ marginTop: 4 }}>
          Looking on this network and on Tailscale
          {state?.tailscale.login ? ` · ${state.tailscale.login}` : ""}
        </p>
        {discoverError ? (
          <div style={{ marginTop: 10 }}>
            <Alert tone="danger" message={discoverError} />
          </div>
        ) : null}

        {discovering ? (
          <div style={{ marginTop: 14 }}>
            <Skeleton height={80} />
          </div>
        ) : (
          <>
            {onNetwork.length > 0 ? (
              <div className="mdv-discover-group">
                <span className="mdv-discover-label">On this network</span>
                {onNetwork.map((d) => (
                  <div
                    key={d.id || d.lan_addr || d.host || d.name}
                    className="mdv-discover-row"
                  >
                    <div className="mdv-discover-info">
                      <strong>{d.name}</strong>
                      <span>
                        {d.lan_addr?.split(":")[0] || d.host}
                        {d.version ? ` · Lana ${d.version}` : ""}
                        {d.via?.includes("tailscale")
                          ? " · also on Tailscale"
                          : ""}
                      </span>
                    </div>
                    {d.linked ? (
                      <Badge tone="gray">Linked</Badge>
                    ) : (
                      <Button
                        variant="primary"
                        onClick={() => void handleStartLink(d)}
                      >
                        Link
                      </Button>
                    )}
                  </div>
                ))}
              </div>
            ) : null}

            {onTailscale.length > 0 ? (
              <div className="mdv-discover-group">
                <span className="mdv-discover-label">On Tailscale</span>
                {onTailscale.map((d) => (
                  <div
                    key={d.id || d.host || d.name}
                    className="mdv-discover-row"
                  >
                    <div className="mdv-discover-info">
                      <strong>{d.name}</strong>
                      <span>
                        {d.kind === "lana"
                          ? `${d.host}${d.version ? ` · Lana ${d.version}` : ""}`
                          : d.kind === "no_lana"
                            ? "Lana is not running there. Start it, then look again."
                            : d.kind === "phone"
                              ? "A phone. Open Lana there in the browser instead."
                              : "Offline"}
                      </span>
                    </div>
                    {d.kind === "lana" ? (
                      d.linked ? (
                        <Badge tone="gray">Linked</Badge>
                      ) : (
                        <Button
                          variant="primary"
                          onClick={() => void handleStartLink(d)}
                        >
                          Link
                        </Button>
                      )
                    ) : (
                      <Badge tone="gray">
                        {d.kind === "no_lana"
                          ? "No Lana"
                          : d.kind === "phone"
                            ? "Phone"
                            : "Offline"}
                      </Badge>
                    )}
                  </div>
                ))}
              </div>
            ) : null}

            {onNetwork.length === 0 && onTailscale.length === 0 ? (
              <p className="mdv-help" style={{ marginTop: 14 }}>
                No laptops found yet.
              </p>
            ) : null}
          </>
        )}

        <p className="mdv-help" style={{ marginTop: 16 }}>
          <strong>Not in the list?</strong> Lana must run on the other laptop.
          At home both must be on the same network; away, both must be on the
          same Tailscale account. On NixOS: <code>services.lana.enable = true;</code>
        </p>

        <div
          style={{
            display: "flex",
            justifyContent: "flex-end",
            gap: 8,
            marginTop: 16,
          }}
        >
          <Button variant="secondary" onClick={() => setDiscoverOpen(false)}>
            Cancel
          </Button>
          <Button
            variant="secondary"
            disabled={discovering}
            onClick={() => void runDiscover()}
          >
            Look again
          </Button>
        </div>
      </Modal>
      ) : null}

      {/* MD·3 left: enter pairing code */}
      {pairReq ? (
      <Modal
        title={`Enter the code from ${pairReq.peerName}`}
        onClose={() => void handleCancelPair()}
      >
        <form onSubmit={handleSubmitCode}>
          <p className="mdv-help">
            Lana on {pairReq.peerName} now shows a 6-digit code. Type it here
            to link the two laptops.
          </p>
          <div style={{ marginTop: 14 }}>
            <Input
              className="mdv-code-input"
              aria-label="6-digit pairing code"
              inputMode="numeric"
              maxLength={7}
              placeholder="000000"
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
          </div>
          {pairError ? (
            <div style={{ marginTop: 10 }}>
              <Alert tone="danger" message={pairError} />
            </div>
          ) : null}
          <p className="mdv-help" style={{ marginTop: 10 }}>
            The code changes every 5 minutes. 5 wrong tries cancel the link.
          </p>
          <div
            style={{
              display: "flex",
              justifyContent: "flex-end",
              gap: 8,
              marginTop: 16,
            }}
          >
            <Button
              type="button"
              variant="secondary"
              onClick={() => void handleCancelPair()}
            >
              Cancel
            </Button>
            <Button type="submit" variant="primary" disabled={pairBusy}>
              Link laptops
            </Button>
          </div>
        </form>
      </Modal>
      ) : null}

      {/* Unlink confirmation */}
      {unlinkTarget ? (
      <Modal
        title={`Unlink ${unlinkTarget.name}?`}
        onClose={() => setUnlinkTarget(null)}
      >
        <p className="mdv-help">
          This removes the link immediately. Its agents, terminals and knowledge
          will be hidden here, and its secret will be refused on both laptops.
        </p>
        <div
          style={{
            display: "flex",
            justifyContent: "flex-end",
            gap: 8,
            marginTop: 16,
          }}
        >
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
        </div>
      </Modal>
      ) : null}
    </main>
  );
}
