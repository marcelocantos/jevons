depends_on arch: :arm64
depends_on :macos

# `jevons serve` exits cleanly, saying what to do, until `jevons connect` has
# written its settings; launchd restarts it only after a failure.
service do
  run [opt_bin/"jevons", "serve", "--addr", "127.0.0.1:13741"]
  environment_variables PATH: std_service_path_env
  keep_alive successful_exit: false
  process_type :interactive
  log_path var/"log/jevons.log"
  error_log_path var/"log/jevons.log"
end

def caveats
  <<~EOS
    Jevons keeps its data in ~/Library/Application Support/Jevons (or in
    JEVONS_HOME when set). Connect it to a T3 Code conversation, then start it:

      jevons connect --browser --url T3_ADDRESS --access LEVEL --thread THREAD_ID
      brew services start jevons

    It listens on 127.0.0.1:13741 only. The service log is
    #{var}/log/jevons.log.

    Upgrading from 0.19 or earlier: this formula now installs the standalone
    Jevons service (`jevons`) in place of the old daemon (`jevonsd`), which is
    removed. Nothing of the old daemon's data is read or deleted. See
    https://github.com/marcelocantos/jevons#upgrading-from-019
  EOS
end
