import { useInterval } from "usehooks-ts";
import { LuCopy } from "react-icons/lu";
import { useEffect, useRef, useState } from "react";

import { m } from "@localizations/messages.js";
import { useRTCStore, useUiStore } from "@hooks/stores";
import { createChartArray, Metric } from "@components/Metric";
import { SettingsSectionHeader } from "@components/SettingsSectionHeader";
import SidebarHeader from "@components/SidebarHeader";
import { someIterable } from "@/utils";
import { GridCard } from "@components/Card";
import { Button } from "@components/Button";
import { useCopyToClipboard } from "@components/useCopyToClipBoard";
import notifications from "@/notifications";
import VideoPipelineStats from "./VideoPipelineStats";
import { receiverStats, type ReceiverStats } from "./videoStats";

// Charts sample at one-second resolution, independently of the receiver's
// half-second deltas. Keep their bounded history local to this panel.
function appendSample<T extends { timestamp: number }>(history: Map<number, T>, sample: T) {
  const next = new Map(history);
  next.set(Math.floor(sample.timestamp / 1000), sample);
  if (next.size > 130) next.delete(next.keys().next().value!);
  return next;
}

export default function ConnectionStatsSidebar() {
  const sidebarView = useUiStore(s => s.sidebarView);
  const setSidebarView = useUiStore(s => s.setSidebarView);
  const peerConnection = useRTCStore(s => s.peerConnection);
  const mediaStream = useRTCStore(s => s.mediaStream);
  const [inboundVideoRtpStats, setInbound] = useState(new Map<number, RTCInboundRtpStreamStats>());
  const [iceCandidatePairStats, setPairs] = useState(new Map<number, RTCIceCandidatePairStats>());
  const [remoteIPAddress, setRemoteIPAddress] = useState<string | null>(null);

  const [receiver, setReceiver] = useState<ReceiverStats>();
  const previous = useRef<RTCInboundRtpStreamStats | undefined>(undefined);
  const collecting = useRef(false);

  useEffect(() => {
    previous.current = undefined;
    setInbound(new Map());
    setPairs(new Map());
    setReceiver(undefined);
    setRemoteIPAddress(null);
  }, [peerConnection, mediaStream]);

  useInterval(function collectWebRTCStats() {
    (async () => {
      if (!mediaStream) return;

      const videoTrack = mediaStream.getVideoTracks()[0];
      if (!videoTrack) return;

      if (!peerConnection || collecting.current) return;
      collecting.current = true;
      try {
        const stats = await peerConnection.getStats();
        const active = useRTCStore.getState();
        if (peerConnection !== active.peerConnection || mediaStream !== active.mediaStream) return;

        // Reports need not be in dependency order. Follow the selected pair
        // rather than accidentally mixing several nominated pairs.
        const reports = Array.from(stats.values());
        const selectedId = reports.find(
          r => r.type === "transport" && r.selectedCandidatePairId,
        )?.selectedCandidatePairId;
        const pair = selectedId
          ? stats.get(selectedId)
          : reports.find(
              r => r.type === "candidate-pair" && r.nominated && r.state === "succeeded",
            );
        if (pair) {
          setPairs(prev => appendSample(prev, pair));
          const remote = stats.get(pair.remoteCandidateId);
          setRemoteIPAddress(remote?.address ?? null);
        }
        const inbound = reports.find(
          r =>
            r.type === "inbound-rtp" &&
            (r.kind ?? r.mediaType) === "video" &&
            (!r.trackIdentifier || r.trackIdentifier === videoTrack.id),
        );
        if (inbound) {
          setInbound(prev => appendSample(prev, inbound));
          setReceiver(
            receiverStats(previous.current, inbound, stats.get(inbound.codecId)?.mimeType),
          );
        } else {
          setReceiver(undefined);
        }
        previous.current = inbound;
      } catch (error) {
        console.debug("WebRTC stats unavailable", error);
      } finally {
        collecting.current = false;
      }
    })();
  }, 500);

  const jitterBufferDelay = createChartArray(inboundVideoRtpStats, "jitterBufferDelay");
  const jitterBufferEmittedCount = createChartArray(
    inboundVideoRtpStats,
    "jitterBufferEmittedCount",
  );

  const jitterBufferAvgDelayData = jitterBufferDelay.map((d, idx) => {
    if (idx === 0) return { date: d.date, metric: null };
    const prevDelay = jitterBufferDelay[idx - 1]?.metric as number | null | undefined;
    const currDelay = d.metric as number | null | undefined;
    const prevCountEmitted =
      (jitterBufferEmittedCount[idx - 1]?.metric as number | null | undefined) ?? null;
    const currCountEmitted =
      (jitterBufferEmittedCount[idx]?.metric as number | null | undefined) ?? null;

    if (
      prevDelay == null ||
      currDelay == null ||
      prevCountEmitted == null ||
      currCountEmitted == null
    ) {
      return { date: d.date, metric: null };
    }

    const deltaDelay = currDelay - prevDelay;
    const deltaEmitted = currCountEmitted - prevCountEmitted;

    // Guard counter resets or no emitted frames
    if (deltaDelay < 0 || deltaEmitted <= 0) {
      return { date: d.date, metric: null };
    }

    const valueMs = Math.round((deltaDelay / deltaEmitted) * 1000);
    return { date: d.date, metric: valueMs };
  });

  const { copy } = useCopyToClipboard();

  return (
    <div className="grid h-full grid-rows-(--grid-headerBody) shadow-xs">
      <SidebarHeader title={m.connection_stats_sidebar()} setSidebarView={setSidebarView} />
      <div className="h-full space-y-4 overflow-y-scroll bg-white px-4 py-2 pb-8 dark:bg-slate-900">
        <div className="space-y-4">
          {sidebarView === "connection-stats" && (
            <div className="space-y-8">
              <VideoPipelineStats key={mediaStream?.id} receiver={receiver} />
              {/* Connection Group */}
              <div className="space-y-3">
                <SettingsSectionHeader
                  title={m.connection_stats_connection()}
                  description={m.connection_stats_connection_description()}
                />
                {remoteIPAddress && (
                  <div className="flex items-center justify-between">
                    <div className="text-sm text-slate-600 dark:text-slate-400">
                      {m.connection_stats_remote_ip_address()}
                    </div>
                    <div className="flex items-center">
                      <GridCard cardClassName="rounded-r-none">
                        <div className="flex h-[34px] items-center px-3 font-mono text-xs text-black select-all dark:text-white">
                          {remoteIPAddress}
                        </div>
                      </GridCard>
                      <Button
                        className="rounded-l-none border-l-slate-800/30 dark:border-slate-300/20"
                        size="SM"
                        type="button"
                        theme="light"
                        LeadingIcon={LuCopy}
                        onClick={async () => {
                          if (await copy(remoteIPAddress)) {
                            notifications.success(
                              m.connection_stats_remote_ip_address_copy_success({
                                ip: remoteIPAddress,
                              }),
                            );
                          } else {
                            notifications.error(m.connection_stats_remote_ip_address_copy_error());
                          }
                        }}
                      />
                    </div>
                  </div>
                )}
                <Metric
                  title={m.connection_stats_round_trip_time()}
                  description={m.connection_stats_round_trip_time_description()}
                  stream={iceCandidatePairStats}
                  metric="currentRoundTripTime"
                  map={x => ({
                    date: x.date,
                    metric: x.metric != null ? Math.round(x.metric * 1000) : null,
                  })}
                  domain={[0, 600]}
                  unit={m.connection_stats_unit_milliseconds()}
                />
              </div>

              {/* Video Group */}
              <div className="space-y-3">
                <SettingsSectionHeader
                  title={m.connection_stats_video()}
                  description={m.connection_stats_video_description()}
                />

                {/* RTP Jitter */}
                <Metric
                  title={m.connection_stats_network_stability()}
                  badge={m.connection_stats_badge_jitter()}
                  badgeTheme="light"
                  description={m.connection_stats_network_stability_description()}
                  stream={inboundVideoRtpStats}
                  metric="jitter"
                  map={x => ({
                    date: x.date,
                    metric: x.metric != null ? Math.round(x.metric * 1000) : null,
                  })}
                  domain={[0, 10]}
                  unit={m.connection_stats_unit_milliseconds()}
                />

                {/* Playback Delay */}
                <Metric
                  title={m.connection_stats_playback_delay()}
                  description={m.connection_stats_playback_delay_description()}
                  badge={m.connection_stats_badge_jitter_buffer_avg_delay()}
                  badgeTheme="light"
                  data={jitterBufferAvgDelayData}
                  gate={inboundVideoRtpStats}
                  supported={
                    someIterable(inboundVideoRtpStats, ([, x]) => x.jitterBufferDelay != null) &&
                    someIterable(
                      inboundVideoRtpStats,
                      ([, x]) => x.jitterBufferEmittedCount != null,
                    )
                  }
                  domain={[0, 30]}
                  unit={m.connection_stats_unit_milliseconds()}
                />

                {/* Packets Lost */}
                <Metric
                  title={m.connection_stats_packets_lost()}
                  description={m.connection_stats_packets_lost_description()}
                  stream={inboundVideoRtpStats}
                  metric="packetsLost"
                  domain={[0, 100]}
                  unit={m.connection_stats_unit_packets()}
                />

                {/* Frames Per Second */}
                <Metric
                  title={m.connection_stats_frames_per_second()}
                  description={m.connection_stats_frames_per_second_description()}
                  stream={inboundVideoRtpStats}
                  metric="framesPerSecond"
                  domain={[0, 80]}
                  unit={m.connection_stats_unit_frames_per_second()}
                />
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
