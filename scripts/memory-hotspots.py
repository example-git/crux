#!/usr/bin/env python3
"""Compare Go heap snapshots during an interactive Crux workload.

CRUX_PROFILE=1 ./crux prefers 6060 and logs the actual port if busy.
For a second instance, use CRUX_PROFILE=6061 ./crux and pass --port 6061
here. Keep Crux running until sampling ends.
The localhost profiler is unauthenticated; keep it off outside diagnostics.
Each snapshot requests a GC, which can briefly pause the profiled process.
"""

import argparse
import http.client
import pathlib
import shutil
import subprocess
import tempfile
import time


def snapshot(path, port):
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=60)
    try:
        conn.request('GET', '/debug/pprof/heap?gc=1')
        response = conn.getresponse()
        if response.status != 200:
            raise RuntimeError(f'heap profile returned HTTP {response.status}')
        with path.open('xb') as dest:
            shutil.copyfileobj(response, dest)
    finally:
        conn.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--port', type=int, default=6060,
                        help='local pprof port (default: 6060)')
    parser.add_argument('--interval', type=int, default=30,
                        help='seconds between snapshots')
    parser.add_argument('--samples', type=int, default=3,
                        help='snapshots including baseline')
    args = parser.parse_args()
    if args.samples < 2 or args.interval < 1:
        parser.error('use at least two samples and a positive interval')
    if not shutil.which('go'):
        parser.error('go tool pprof requires Go on PATH')
    directory = pathlib.Path(tempfile.mkdtemp(prefix='crux-heap-'))
    print(f'Profiles and reports: {directory}', flush=True)
    baseline = directory / 'baseline.pb.gz'
    try:
        snapshot(baseline, args.port)
        print('Baseline saved. Exercise the workload now.', flush=True)
        for index in range(1, args.samples):
            time.sleep(args.interval)
            current = directory / f'heap-{index}.pb.gz'
            snapshot(current, args.port)
            for metric, title in [
                ('inuse_space', 'Net live Go heap change'),
                ('alloc_space', 'Total Go allocations since baseline'),
            ]:
                print(f'\nSample {index}: {title}', flush=True)
                report = subprocess.check_output([
                    'go', 'tool', 'pprof', '-top', '-nodecount=15',
                    f'-sample_index={metric}', '-base', str(baseline),
                    str(current),
                ], text=True)
                output = directory / f'{metric}-{index}.txt'
                output.write_text(report, encoding='utf-8')
                print(report, flush=True)
    except (OSError, http.client.HTTPException, RuntimeError,
            subprocess.CalledProcessError) as exc:
        raise SystemExit(
            f'Profile error: {exc}. Check pprof on 127.0.0.1:{args.port}.'
        ) from exc


if __name__ == '__main__':
    main()
