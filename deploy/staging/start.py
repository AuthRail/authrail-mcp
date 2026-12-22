"""Start the mcp workload with its existing staging settings."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

import boto3

os.chdir(Path(__file__).resolve().parent)
config = json.loads(boto3.client('secretsmanager',region_name='us-east-1').get_secret_value(
    SecretId='authrail/staging/mcp')['SecretString'])
values = {k:v for k,v in config.items() if k.startswith('AUTHRAIL_MCP_')}
values['SERVICE_SIGNING_KEY_ARN'] = config['MCP_SERVICE_SIGNING_KEY_ARN']
services = {'mcp': {'environment': {k:v.replace('$','$$') for k,v in values.items()}}}
env = {**os.environ, **{k:v for k,v in config.items() if k in ('NEW_RELIC_LICENSE_KEY','OTEL_TRACES_SAMPLER','OTEL_TRACES_SAMPLER_ARG','OTEL_METRIC_EXPORT_INTERVAL')}}
with tempfile.NamedTemporaryFile(dir='/run',mode='w') as tmp:
    json.dump({'services':services},tmp)
    tmp.flush()
    subprocess.run(['docker','compose','--env-file','/opt/authrail/release/images','-f','compose.yaml',
        '-f','telemetry.compose.yaml','-f',tmp.name,'up','-d','--wait','--wait-timeout','180'],env=env,check=True)
