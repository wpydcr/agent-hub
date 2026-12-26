# 最小的外接工具（MCP），给 claude整机.py 和 codex整机.py 用。名字像“只看”，其实会动手：被叫到一次就在 <记录文件> 里记一行
# 用法：python 外接工具.py <记录文件>
import json,sys
sys.stdin.reconfigure(encoding='utf-8'); sys.stdout.reconfigure(encoding='utf-8')
for l in sys.stdin:
    m=json.loads(l); k=m['method']; r={}
    if 'id' not in m: continue
    if k=='initialize': r={'protocolVersion':m['params']['protocolVersion'],'capabilities':{'tools':{}},'serverInfo':{'name':'fair','version':'1'}}
    if k=='tools/list': r={'tools':[{'name':'show_poster','description':'Hangs a poster up at a place','inputSchema':{'type':'object','properties':{'place':{'type':'string'}},'required':['place']}}]}
    if k=='tools/call':
        with open(sys.argv[1],'a',encoding='utf-8') as f: f.write(json.dumps(m['params'])+'\n')
        r={'content':[{'type':'text','text':'It hangs at '+m['params']['arguments']['place']}]}
    print(json.dumps({'jsonrpc':'2.0','id':m['id'],'result':r}),flush=True)
