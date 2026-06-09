#!/usr/bin/env python3
"""
Simple test tool to send telemetry data for N assets to the backend.

Usage:
    python test_data_generator.py --assets 5 --duration 60 --rps 25
    
    --assets: number of assets (default: 5)
    --duration: how long to run in seconds (default: 60)
    --rps: requests per second (default: 25)
    --base-url: backend URL (default: http://localhost:8080)
    --register: register assets first (default: True)
"""

import argparse
import concurrent.futures
import json
import random
import time
from datetime import datetime
from urllib.request import Request, urlopen
from urllib.error import URLError

# Metric configuration
METRICS = {
    "temperature": {"min": 65, "max": 850, "unit": "celsius"},
    "humidity": {"min": 30, "max": 70, "unit": "percent"},
    "airflow": {"min": 7000, "max": 10000, "unit": "m3/h"},
    "vibration": {"min": 100, "max": 200, "unit": "hz"},
    "power": {"min": 3.5, "max": 5.5, "unit": "kw"},
}

ASSET_TYPES = ["hvac-cooler", "pdu", "server"]
LOCATIONS = ["row-a", "row-b", "row-c", "row-d"]


class TestDataGenerator:
    def __init__(self, base_url, num_assets, duration, rps, register=True):
        self.base_url = base_url.rstrip("/")
        self.num_assets = num_assets
        self.duration = duration
        self.rps = rps
        self.register = register
        self.assets = [f"asset-{i+1:03d}" for i in range(num_assets)]
        self.stats = {
            "sent": 0,
            "errors": 0,
            "start_time": None,
            "end_time": None,
        }

    def http_request(self, method, endpoint, data=None):
        """Make HTTP request to backend."""
        url = f"{self.base_url}{endpoint}"
        headers = {"Content-Type": "application/json"}

        try:
            if data:
                data_bytes = json.dumps(data).encode("utf-8")
            else:
                data_bytes = None

            req = Request(
                url,
                data=data_bytes,
                headers=headers,
                method=method,
            )
            with urlopen(req, timeout=10) as response:
                response_data = response.read().decode("utf-8")
                return response.status, response_data
        except URLError as e:
            raise Exception(f"{method} {endpoint}: {e}")

    def register_assets(self):
        """Register N assets with the backend."""
        print(f"Registering {self.num_assets} assets...")
        for i, asset_id in enumerate(self.assets):
            try:
                asset_type = ASSET_TYPES[i % len(ASSET_TYPES)]
                location = LOCATIONS[i % len(LOCATIONS)]

                status, response = self.http_request(
                    "POST",
                    "/assets",
                    {
                        "asset_id": asset_id,
                        "type": asset_type,
                        "location": location,
                        "metadata": {"model": f"Test-{i+1}"},
                    },
                )

                if status in [200, 201]:
                    print(f"  ✓ {asset_id} registered")
                else:
                    print(f"  ✗ {asset_id}: status {status}")
                    self.stats["errors"] += 1

            except Exception as e:
                print(f"  ✗ {asset_id}: {e}")
                self.stats["errors"] += 1

    def send_telemetry(self, asset_id):
        """Send one telemetry reading for an asset."""
        metric = random.choice(list(METRICS.keys()))
        metric_config = METRICS[metric]
        value = random.uniform(metric_config["min"], metric_config["max"])

        payload = {
            "metric_type": metric,
            "value": round(value, 2),
            "unit": metric_config["unit"],
            "timestamp": datetime.utcnow().isoformat() + "Z",
        }

        try:
            status, response = self.http_request(
                "POST",
                f"/assets/{asset_id}/telemetry",
                payload,
            )

            if status in [202, 200]:
                self.stats["sent"] += 1
                return True
            else:
                self.stats["errors"] += 1
                return False

        except Exception as e:
            print(f"Error sending telemetry for {asset_id}: {e}")
            self.stats["errors"] += 1
            return False

    def emit_telemetry_batch(self):
        """Emit one batch of telemetry (RPS / 10 readings)."""
        batch_size = max(1, self.rps // 10)

        for _ in range(batch_size):
            asset_id = random.choice(self.assets)
            self.send_telemetry(asset_id)

    def run(self):
        """Run the test data generator."""
        print(f"\n{'='*60}")
        print(f"Phase 1 Test Data Generator")
        print(f"{'='*60}")
        print(f"Backend URL:  {self.base_url}")
        print(f"Assets:       {self.num_assets}")
        print(f"Duration:     {self.duration} seconds")
        print(f"Target RPS:   {self.rps}")
        print(f"{'='*60}\n")

        # Register assets
        if self.register:
            self.register_assets()
            time.sleep(0.5)

        # Emit telemetry
        self.stats["start_time"] = time.time()
        print(f"\nEmitting telemetry ({self.rps} rps for {self.duration}s)...")

        batch_interval = 0.1  # Emit batch every 100ms
        iterations = int(self.duration / batch_interval)

        for i in range(iterations):
            self.emit_telemetry_batch()
            elapsed = time.time() - self.stats["start_time"]
            if elapsed >= self.duration:
                break
            time.sleep(batch_interval)

        self.stats["end_time"] = time.time()

        # Print summary
        self.print_summary()

    def print_summary(self):
        """Print test summary."""
        elapsed = self.stats["end_time"] - self.stats["start_time"]
        actual_rps = self.stats["sent"] / elapsed if elapsed > 0 else 0

        print(f"\n{'='*60}")
        print(f"Test Summary")
        print(f"{'='*60}")
        print(f"Duration:       {elapsed:.2f} seconds")
        print(f"Sent:           {self.stats['sent']} telemetry readings")
        print(f"Errors:         {self.stats['errors']}")
        print(f"Actual RPS:     {actual_rps:.2f}")
        print(f"Success rate:   {100 * self.stats['sent'] / (self.stats['sent'] + self.stats['errors']):.1f}%")
        print(f"{'='*60}\n")

    def verify_backend(self):
        """Verify backend has the data."""
        print("Verifying backend state...")
        try:
            status, response = self.http_request("GET", "/assets")
            if status == 200:
                assets_data = json.loads(response)
                print(f"  ✓ {len(assets_data.get('assets', []))} assets in backend")

                # Check twins
                for asset_id in self.assets[:3]:  # Check first 3
                    status, response = self.http_request("GET", f"/assets/{asset_id}/twin")
                    if status == 200:
                        twin = json.loads(response)
                        print(
                            f"  ✓ {asset_id}: {twin['current_metrics'].get('temperature_c', 'N/A')}°C"
                        )

        except Exception as e:
            print(f"  ✗ Error verifying: {e}")


def main():
    parser = argparse.ArgumentParser(
        description="Send telemetry data for N assets to Phase 1 backend"
    )
    parser.add_argument(
        "--assets",
        type=int,
        default=5,
        help="Number of assets to create (default: 5)",
    )
    parser.add_argument(
        "--duration",
        type=int,
        default=60,
        help="Duration in seconds (default: 60)",
    )
    parser.add_argument(
        "--rps",
        type=int,
        default=25,
        help="Target requests per second (default: 25)",
    )
    parser.add_argument(
        "--base-url",
        default="http://localhost:8080",
        help="Backend base URL (default: http://localhost:8080)",
    )
    parser.add_argument(
        "--no-register",
        action="store_true",
        help="Skip asset registration (assume they exist)",
    )
    parser.add_argument(
        "--verify",
        action="store_true",
        help="Verify backend after test completes",
    )

    args = parser.parse_args()

    generator = TestDataGenerator(
        base_url=args.base_url,
        num_assets=args.assets,
        duration=args.duration,
        rps=args.rps,
        register=not args.no_register,
    )

    try:
        generator.run()
        if args.verify:
            generator.verify_backend()
    except KeyboardInterrupt:
        print("\nInterrupted by user")
    except Exception as e:
        print(f"\nError: {e}")


if __name__ == "__main__":
    main()
