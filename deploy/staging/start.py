"""Start independent MCP workloads with scoped AWS and signing identities."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

import boto3

os.chdir(Path(__file__).resolve().parent)
config = json.loads(boto3.client('secretsmanager',region_name='us-east-1').get_secret_value(
    SecretId='authrail/staging/mcp')['SecretString'])
def service(prefix, key):
    values = {k:v for k,v in config.items() if k.startswith(prefix)}
    values['SERVICE_SIGNING_KEY_ARN'] = config[key]
    if prefix == 'AUTHRAIL_GATEWAY_':
        values['SERVER_SERVICE_PUBLIC_KEYS'] = config['SERVER_SERVICE_PUBLIC_KEYS']
    return {'environment':{k:v.replace('$','$$') for k,v in values.items()}}
services = {'mcp':service('AUTHRAIL_MCP_', 'MCP_SERVICE_SIGNING_KEY_ARN'),
            'gateway-adapter':service('AUTHRAIL_GATEWAY_', 'GATEWAY_SERVICE_SIGNING_KEY_ARN')}
env = {**os.environ, **{k:v for k,v in config.items() if k in ('NEW_RELIC_LICENSE_KEY','OTEL_TRACES_SAMPLER','OTEL_TRACES_SAMPLER_ARG','OTEL_METRIC_EXPORT_INTERVAL')}}
with tempfile.NamedTemporaryFile(dir='/run',mode='w') as tmp:
    json.dump({'services':services},tmp)
    tmp.flush()
    subprocess.run(['docker','compose','--env-file','/opt/authrail/release/images','-f','compose.yaml',
        '-f','telemetry.compose.yaml','-f',tmp.name,'up','-d','--wait','--wait-timeout','180'],env=env,check=True)
