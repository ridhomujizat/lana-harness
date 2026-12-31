import { afterEach, expect, it, vi } from "vitest";

function fakeAudio() {
  const ended: Array<() => void> = [];
  const param = { setValueAtTime() {}, exponentialRampToValueAtTime() {} };
  const audio = {
    currentTime: 0,
    state: "suspended",
    resume: vi.fn(async () => { audio.state = "running"; }),
    suspend: vi.fn(async () => { audio.state = "suspended"; }),
    createGain: () => ({ gain: param, connect() {} }),
    createOscillator: () => ({
      frequency: param,
      connect: (target: unknown) => target,
      onended() {},
      start() {},
      stop() { ended.push(this.onended); },
    }),
  };
  const ctor = vi.fn(function () { return audio; });
  vi.stubGlobal("AudioContext", ctor);
  return { audio, ctor, ended };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
  window.localStorage.removeItem("lana.workbench.sound");
});

it("leaves audio suspended between alerts, including overlapping chimes", async () => {
  const { audio, ended } = fakeAudio();
  const { unlockAudio, chime } = await import("./workbench-sound");
  unlockAudio();
  await vi.waitFor(() => expect(audio.suspend).toHaveBeenCalledOnce());
  unlockAudio();
  expect(audio.resume).toHaveBeenCalledOnce();
  chime("done");
  chime("needs");
  expect(ended).toHaveLength(5);
  expect(audio.state).toBe("running");
  for (const finish of ended.slice(0, -1)) finish();
  expect(audio.state).toBe("running");
  ended[4]!();
  expect(audio.state).toBe("suspended");
});

it("does not open the audio device when muted", async () => {
  const { ctor } = fakeAudio();
  const { unlockAudio, setSoundEnabled, chime } = await import("./workbench-sound");
  setSoundEnabled(false);
  unlockAudio();
  chime("needs");
  expect(ctor).not.toHaveBeenCalled();
});
