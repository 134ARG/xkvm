import { useNavigate } from "react-router";
import { ArrowLeftEndOnRectangleIcon } from "@heroicons/react/16/solid";

import api from "@/api";
import LogoBlueIcon from "@assets/logo-blue.svg";
import LogoWhiteIcon from "@assets/logo-white.svg";
import { useHidStore, useRTCStore } from "@hooks/stores";
import Container from "@components/Container";
import PeerConnectionStatusCard from "@components/PeerConnectionStatusCard";
import USBStateStatus from "@components/USBStateStatus";
import { m } from "@localizations/messages.js";

export default function Header({ isLoggedIn }: { isLoggedIn: boolean }) {
  const peerConnectionState = useRTCStore(state => state.peerConnectionState);
  const usbState = useHidStore(state => state.usbState);
  const navigate = useNavigate();

  async function logout() {
    const response = await api.POST("/auth/logout");
    if (response.ok) navigate("/login-local", { replace: true });
  }

  return (
    <div className="w-full border-b border-b-slate-800/20 bg-white select-none dark:border-b-slate-300/20 dark:bg-slate-900">
      <Container>
        <div className="flex h-14 items-center justify-between">
          <div className="shrink-0">
            <img src={LogoBlueIcon} alt="" className="h-6 dark:hidden" />
            <img src={LogoWhiteIcon} alt="" className="hidden h-6 dark:block" />
          </div>
          <div className="flex items-center gap-4">
            <div className="hidden items-stretch gap-2 md:flex">
              <div className="w-[159px]">
                <PeerConnectionStatusCard state={peerConnectionState} title={m.xkvm_device()} />
              </div>
              <div className="w-[159px]">
                <USBStateStatus state={usbState} peerConnectionState={peerConnectionState} />
              </div>
            </div>
            {isLoggedIn && (
              <button
                type="button"
                className="flex items-center gap-2 rounded-md px-2 py-1.5 font-display text-sm hover:bg-slate-100 dark:text-white dark:hover:bg-slate-700"
                onClick={logout}
              >
                <ArrowLeftEndOnRectangleIcon className="size-4" />
                {m.log_out()}
              </button>
            )}
          </div>
        </div>
      </Container>
    </div>
  );
}
