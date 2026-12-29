import { lazy } from "react";
import ReactDOM from "react-dom/client";
import {
  createBrowserRouter,
  isRouteErrorResponse,
  redirect,
  type RouteObject,
  RouterProvider,
  useRouteError,
} from "react-router";
import "./index.css";
import { ExclamationTriangleIcon } from "@heroicons/react/16/solid";

import { initTestHooks } from "@/test/testHooks";
import api, { isNative, type Device } from "@/api";
import { useNativeConfig } from "@/stores/nativeConfigStore";
import { m } from "@localizations/messages.js";
import Card from "@components/Card";
import EmptyCard from "@components/EmptyCard";
import NotFoundPage from "@components/NotFoundPage";
import DeviceRoute from "@routes/device";
import WelcomeRoute from "@routes/welcome-local";
import LoginLocalRoute from "@routes/login-local";
import WelcomeLocalModeRoute from "@routes/welcome-local.mode";
import WelcomeLocalPasswordRoute from "@routes/welcome-local.password";
import SettingsAccessIndexRoute from "@routes/settings.access._index";
import Notifications from "@/notifications";

const OtherSessionRoute = lazy(() => import("@routes/other-session"));
const MountRoute = lazy(() => import("@routes/mount"));
const SettingsRoute = lazy(() => import("@routes/settings"));
const SettingsMouseRoute = lazy(() => import("@routes/settings.mouse"));
const SettingsKeyboardRoute = lazy(() => import("@routes/settings.keyboard"));
const SettingsAdvancedRoute = lazy(() => import("@routes/settings.advanced"));
const SettingsVideoRoute = lazy(() => import("@routes/settings.video"));
const SettingsAppearanceRoute = lazy(() => import("@routes/settings.appearance"));
const SettingsGeneralIndexRoute = lazy(() => import("@routes/settings.general._index"));
const SettingsNetworkRoute = lazy(() => import("@routes/settings.network"));
const SettingsHostEventsRoute = lazy(() => import("@routes/settings.events"));
const SettingsHardwareRoute = lazy(() => import("@routes/settings.hardware"));
const SecurityAccessLocalAuthRoute = lazy(() => import("@routes/settings.access.local-auth"));
const SettingsMacrosRoute = lazy(() => import("@routes/settings.macros"));
const SettingsMacrosAddRoute = lazy(() => import("@routes/settings.macros.add"));
const SettingsMacrosEditRoute = lazy(() => import("@routes/settings.macros.edit"));
const SettingsConnectionsRoute = lazy(() => import("@routes/settings.connections"));
const NativeSetupRoute = lazy(() => import("@routes/native-setup"));

initTestHooks();

async function isDeviceSetup() {
  if (isNative) {
    const store = useNativeConfig.getState();
    if (!store.config) await store.loadConfig();
    if (!useNativeConfig.getState().currentConnection) throw redirect("/setup");
  }

  const response = await api.GET("/device/status");
  if (!response.ok) throw response;
  const status: { isSetup: boolean } = await response.json();
  return status.isSetup;
}

async function welcomeLoader() {
  if (await isDeviceSetup()) throw redirect("/");
  return null;
}

async function loadDevice() {
  if (!(await isDeviceSetup())) throw redirect("/welcome");
  const response = await api.GET("/device");
  if (response.status === 401) return null;
  if (!response.ok) throw response;
  return response.json() as Promise<Device>;
}

const settings: RouteObject[] = [
  { index: true, loader: () => redirect("/settings/general") },
  { path: "general", element: <SettingsGeneralIndexRoute /> },
  { path: "mouse", element: <SettingsMouseRoute /> },
  { path: "keyboard", element: <SettingsKeyboardRoute /> },
  { path: "advanced", element: <SettingsAdvancedRoute /> },
  { path: "network", element: <SettingsNetworkRoute /> },
  { path: "events", element: <SettingsHostEventsRoute /> },
  { path: "hardware", element: <SettingsHardwareRoute /> },
  {
    path: "access",
    children: [
      { index: true, element: <SettingsAccessIndexRoute /> },
      { path: "local-auth", element: <SecurityAccessLocalAuthRoute /> },
    ],
  },
  { path: "video", element: <SettingsVideoRoute /> },
  { path: "appearance", element: <SettingsAppearanceRoute /> },
  {
    path: "macros",
    children: [
      { index: true, element: <SettingsMacrosRoute /> },
      { path: "add", element: <SettingsMacrosAddRoute /> },
      { path: ":macroId/edit", element: <SettingsMacrosEditRoute /> },
    ],
  },
];

const routes: RouteObject[] = [
  {
    path: "/welcome",
    loader: welcomeLoader,
    children: [
      { index: true, element: <WelcomeRoute /> },
      { path: "mode", element: <WelcomeLocalModeRoute />, action: WelcomeLocalModeRoute.action },
      {
        path: "password",
        element: <WelcomeLocalPasswordRoute />,
        action: WelcomeLocalPasswordRoute.action,
      },
    ],
  },
  {
    path: "/login-local",
    element: <LoginLocalRoute />,
    action: LoginLocalRoute.action,
    loader: async () => {
      if (await loadDevice()) throw redirect("/");
      return null;
    },
  },
  {
    id: "device",
    path: "/",
    element: <DeviceRoute />,
    loader: async () => {
      const device = await loadDevice();
      if (!device) throw redirect("/login-local");
      return device;
    },
    children: [
      { path: "other-session", element: <OtherSessionRoute /> },
      { path: "mount", element: <MountRoute /> },
      { path: "settings", element: <SettingsRoute />, children: settings },
    ],
  },
];

if (isNative) {
  routes.push({ path: "/setup", element: <NativeSetupRoute /> });
  settings.push({ path: "connections", element: <SettingsConnectionsRoute /> });
}

const router = createBrowserRouter([
  {
    errorElement: <ErrorBoundary />,
    HydrateFallback: () => <div className="p-4">{m.loading()}</div>,
    children: routes,
  },
]);

document.addEventListener("DOMContentLoaded", () => {
  ReactDOM.createRoot(document.getElementById("root")!).render(
    <>
      <RouterProvider router={router} />
      <Notifications
        toastOptions={{
          className:
            "rounded-sm border-none bg-white text-black shadow-sm outline-1 outline-slate-800/30",
        }}
        max={2}
      />
    </>,
  );
});

// eslint-disable-next-line react-refresh/only-export-components
function ErrorBoundary() {
  const error = useRouteError();
  if (isRouteErrorResponse(error)) {
    if (error.status === 404) return <NotFoundPage />;
  }

  const getErrorMessage = (err: unknown): string | null => {
    if (isRouteErrorResponse(err)) {
      const data = (err as { data?: unknown }).data;
      if (data && typeof data === "object") {
        const maybeError = (data as Record<string, unknown>)["error"];
        if (maybeError) {
          if (typeof maybeError === "object") {
            const msg = (maybeError as Record<string, unknown>)["message"];
            if (typeof msg === "string") return msg;
          } else if (typeof maybeError === "string") {
            return maybeError;
          }
        }
      }
    }

    if (err && typeof err === "object") {
      const maybeMsg = (err as Record<string, unknown>)["message"];
      if (typeof maybeMsg === "string") return maybeMsg;
    }

    return null;
  };

  const errorMessage = getErrorMessage(error);

  return (
    <div className="h-full w-full">
      <div className="flex h-full items-center justify-center">
        <div className="w-full max-w-2xl">
          <EmptyCard
            IconElm={ExclamationTriangleIcon}
            headline={m.oh_no()}
            description={m.something_went_wrong()}
            BtnElm={
              errorMessage && (
                <Card>
                  <div className="flex items-center font-mono">
                    <div className="flex p-2 text-black dark:text-white">
                      <span className="text-sm">{errorMessage}</span>
                    </div>
                  </div>
                </Card>
              )
            }
          />
        </div>
      </div>
    </div>
  );
}
