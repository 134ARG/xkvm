mod config;

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
  tauri::Builder::default()
    .plugin(tauri_plugin_http::init())
    .plugin(tauri_plugin_fs::init())
    .plugin(tauri_plugin_opener::Builder::new().open_js_links_on_click(false).build())
    .invoke_handler(tauri::generate_handler![
      config::get_config,
      config::save_config,
      config::add_connection,
      config::update_connection,
      config::test_connection,
      config::remove_connection,
      config::set_default_connection,
      config::update_last_connected,
    ])
    .setup(|app| {
      // GTK can leave WebRTC disabled even with media streams and WebGL enabled.
      #[cfg(target_os = "linux")]
      {
        use tauri::Manager;
        use webkit2gtk::{SettingsExt, WebViewExt};
        if let Some(window) = app.get_webview_window("main") {
          window.with_webview(|view| {
            if let Some(settings) = view.inner().settings() {
              settings.set_enable_webrtc(true);
            }
          })?;
        }
      }

      if cfg!(debug_assertions) {
        app.handle().plugin(
          tauri_plugin_log::Builder::default()
            .level(log::LevelFilter::Info)
            .build(),
        )?;
      }
      
      // Initialize config on first run
      if let Err(e) = config::init_config(app.handle().clone()) {
        log::error!("Failed to initialize config: {}", e);
      }
      
      Ok(())
    })
    .run(tauri::generate_context!())
    .expect("error while running tauri application");
}
