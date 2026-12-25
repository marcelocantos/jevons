# What the service may hold

The service holds under 100 MB. It also starts programs, and one of them, the
topic pictures' generator, loads image models. On 2026-12-23 the generator held
28.6 GiB for up to fourteen minutes at a time and put the Mac under memory
pressure. Loadmon counts a service together with what it started, so it
reported "jevons-standalone, 28.7 GiB".

## The generator (`internal/service/topicart.py`)

- MLX keeps every buffer it frees unless its cache is limited, so the cache is
  limited to 256 MB.
- The text model is freed before FLUX's encoders read, and those before it
  draws. T5's and the transformer's layers are read from the SSD as they run
  and never held whole. The pictures are the same, pixel for pixel.
- It peaks at 4.9 GB for a few seconds, and holds about 1.5 GB while it draws.
- A watchdog inside it ends it over 8 GB, over its time, or when macOS reports
  memory pressure. It is inside because a generator outlives a restart of the
  service. Stopped for pressure, the titles left wait and are tried every five
  minutes; none counts as failed.

`JEVONS_TOPIC_ART_TESTS=1 go test ./service -run RealGeneratorMemory` measures
the real models. Run it after changing the script, the models or mflux.

## The service's own check (`internal/service/memory.go`)

Every minute the service reads its own memory and that of every program it
started. It gives spare heap back to the Mac when it holds over 256 MB of heap.
Every ten minutes it logs a line, `memory: …`, with the most held since the
last one. Two readings in a row over a bound (1 GiB for the service, 10 GB for
the programs together) raise the notice `jevons/memory`, which names which it
was and clears itself. When it is the service, a heap profile is kept in the
service's home under `heap/`, the newest three.

To look at any time, on the Mac, as the user the service runs as:

```
jevons memory          # what it holds, and each program it started
jevons memory --heap   # and a heap profile, for go tool pprof
```

Both go over the notices' local socket. Nothing here is on HTTP: pads reach
that, and Tailscale forwards to it from loopback.
