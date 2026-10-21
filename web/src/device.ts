import type { DeviceTraits } from "./types";
export function collectDeviceTraits(): DeviceTraits {
  return {
    user_agent: navigator.userAgent,
    language: navigator.language,
    languages: [...navigator.languages],
    time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    screen: {
      width: screen.width,
      height: screen.height,
      color_depth: screen.colorDepth,
    },
    device_pixel_ratio: devicePixelRatio,
    hardware_concurrency: navigator.hardwareConcurrency ?? null,
    platform: navigator.platform ?? null,
  };
}
