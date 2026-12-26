# 真的 claude 程序 + 本机假模型 + 刚编的插件：会话正跑着一条命令，用户又说了一句。不登录，不碰真实的 ~/.claude、~/.agent-hub。约 20 秒
# 用法：python -X utf8 claude插话.py <claude.exe> <刚编的 agent-hub.exe> [-v] [-off]
# -off 是对照：不装插件，靠钩子的项都要变红；标“放行”和“场面”的项不靠钩子，两边都绿
import sys as _s; _s.stdout.reconfigure(encoding="utf-8",errors="replace")
import http.server,json,os,shutil,subprocess,sys,tempfile,threading,time
SRC=os.path.dirname(os.path.dirname(os.path.abspath(__file__))).replace('\\','/'); EXE=sys.argv[1]; OFF='-off' in sys.argv
T=tempfile.mkdtemp(prefix='agent-hub-t-')
plug=T+'/plugin'; os.makedirs(plug)
for d in ('.claude-plugin','hooks','bin'): shutil.copytree(f'{SRC}/{d}',f'{plug}/{d}')
shutil.copy(sys.argv[2],plug+'/bin/agent-hub.exe')
work=T+'/work'; home=(T+'/home').replace('/','\\'); os.makedirs(work+'/.git'); os.makedirs(home+'/AppData/Local')
main=[]; outs=[]; lock=threading.Lock()
def text_of(m):
    c=m['content']
    if isinstance(c,str): return c
    r=''
    for x in c:
        if x.get('type')=='text': r+=x['text']
        if x.get('type')=='tool_result':
            y=x['content']; r+='[RESULT] '+(y if isinstance(y,str) else ''.join(z.get('text','') for z in y))
    return r
B1={"want":"A poster for the fair","bar":[{"must":"Blue","quote":"make it blue","there":"no"},{"must":"The phone number is on it","quote":"my phone number has to be on it","there":"no"}],"size":"work","tell_them":"A blue poster with your phone number","holds":[{"rule":"No red anywhere","quote":"never red","until":"they lift it"}]}
B2={"want":"A poster with a map","bar":[{"must":"A map of the way there","quote":"put a map on it","there":"no"}],"size":"work","tell_them":"A poster with a map"}
def write(n):
    if n=='sleep': return [{'type':'tool_use','id':f'toolu_{len(main):04d}','name':'PowerShell','input':{'command':'Start-Sleep 8; 40+2; New-Item slow.txt','description':'Slow step'}}]
    return [{'type':'tool_use','id':f'toolu_{len(main):04d}','name':'Write','input':{'file_path':work.replace('/','\\')+'\\'+n,'content':'x'}}]
PLAN=['sleep','sleep','poster.txt','poster.txt',None]
stamp=[]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_HEAD(self): self.send_response(200); self.end_headers()
    def do_GET(self): self.send_response(404); self.end_headers()
    def do_POST(self):
        r=json.loads(self.rfile.read(int(self.headers.get('Content-Length',0))) or b'{}')
        if 'messages' not in r or 'count_tokens' in self.path:
            self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(b'{"input_tokens":10}'); return
        last=text_of(r['messages'][-1]); full='\n'.join(text_of(m) for m in r['messages'])+json.dumps(r.get('system',''),ensure_ascii=False); tools=[t.get('name') for t in r.get('tools',[])]
        with lock:
            if 'You do the thinking that has to come before the doing' in full:
                stop='The session has stopped' in full; outs.append(('停下' if stop else '新消息',full)); stamp.append((round(time.time()-t0,1),'局外人','停下' if stop else '新消息'))
                body=[{'type':'text','text':json.dumps({"leave":True} if stop else B2 if 'put a map on it' in full else B1)}]
            elif 'Write' in tools:
                n=len(main); main.append(last); stamp.append((round(time.time()-t0,1),'主会话',PLAN[n] if n<len(PLAN) else '-'))
                body=write(PLAN[n]) if n<len(PLAN) and PLAN[n] else [{'type':'text','text':'Done.'}]
            else:
                outs.append(('别的小问',full)); body=[{'type':'text','text':'{"ops":[]}'}]
        stop_reason='tool_use' if body[0]['type']=='tool_use' else 'end_turn'
        msg={'id':'msg_x','type':'message','role':'assistant','model':r.get('model','x'),'content':body,'stop_reason':stop_reason,'stop_sequence':None,'usage':{'input_tokens':10,'output_tokens':5}}
        self.send_response(200)
        if not r.get('stream'):
            self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(json.dumps(msg).encode()); return
        self.send_header('Content-Type','text/event-stream'); self.end_headers()
        def ev(t,**k): self.wfile.write(f'event: {t}\ndata: {json.dumps(dict(type=t,**k))}\n\n'.encode())
        ev('message_start',message=dict(msg,content=[],stop_reason=None))
        b=body[0]
        if b['type']=='text':
            ev('content_block_start',index=0,content_block={'type':'text','text':''}); ev('content_block_delta',index=0,delta={'type':'text_delta','text':b['text']})
        else:
            ev('content_block_start',index=0,content_block=dict(b,input={})); ev('content_block_delta',index=0,delta={'type':'input_json_delta','partial_json':json.dumps(b['input'])})
        ev('content_block_stop',index=0); ev('message_delta',delta={'stop_reason':stop_reason,'stop_sequence':None},usage={'output_tokens':5}); ev('message_stop')
t0=time.time()
s=http.server.ThreadingHTTPServer(('127.0.0.1',0),H); threading.Thread(target=s.serve_forever,daemon=True).start()
env={k:v for k,v in os.environ.items() if not k.upper().startswith(('CLAUDE','ANTHROPIC')) and 'proxy' not in k.lower()}
env.update(HOME=home,USERPROFILE=home,APPDATA=home+'\\AppData\\Roaming',LOCALAPPDATA=home+'\\AppData\\Local',ANTHROPIC_BASE_URL=f'http://127.0.0.1:{s.server_port}',ANTHROPIC_API_KEY='not-a-key',CLAUDE_CONFIG_DIR=T+'/claude',AGENT_HUB_HOME=T+'/hub',AGENT_HUB_SCRIPTS='1',CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC='1',CLAUDE_CODE_GIT_BASH_PATH=os.environ.get('CLAUDE_CODE_GIT_BASH_PATH',r'C:\Program Files\Git\bin\bash.exe'))
p=subprocess.Popen([EXE,'-p','--input-format','stream-json','--output-format','stream-json','--verbose',*([] if OFF else ['--plugin-dir',plug]),'--setting-sources','user','--permission-mode','acceptEdits','--allowedTools','PowerShell','--model','claude-opus-5-6'],cwd=work,env=env,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
notes=[]; done=threading.Semaphore(0)
def read():
    for l in p.stdout:
        try: m=json.loads(l)
        except Exception: continue
        if m.get('type')=='system' and m.get('subtype')=='informational': notes.append(str(m.get('content') or m.get('message') or m)[:230])
        if m.get('type')=='result': done.release()
threading.Thread(target=read,daemon=True).start()
def say(t):
    p.stdin.write((json.dumps({'type':'user','origin':{'kind':'human'},'message':{'role':'user','content':t}})+'\n').encode()); p.stdin.flush()
    if not done.acquire(timeout=45): print('等不到结果',t[:30])
def send(t):
    p.stdin.write((json.dumps({'type':'user','origin':{'kind':'human'},'message':{'role':'user','content':t}})+'\n').encode()); p.stdin.flush(); stamp.append((round(time.time()-t0,1),'用户',t[:40]))
send('A poster for the fair please, make it blue, my phone number has to be on it, never red.')
while len(main)<2 and time.time()-t0<40: time.sleep(.2)
time.sleep(3) # 命令正在跑
send('And put a map on it.')
done.acquire(timeout=60); end=time.time()+(2 if OFF else 30)
while not any(k=='停下' for k,_ in outs) and time.time()<end: time.sleep(.2) # 停下是在后台看的，本机忙的时候要好几秒
time.sleep(1)
p.stdin.close()
try: p.wait(15)
except Exception: p.kill()
red=[]; n=0
def ok(name,c,hook=True):
    global n; n+=hook
    if not c and hook: red.append(name)
    print('过' if c else '!! 不过',name)
g=lambda i: main[i] if i<len(main) else ''
news=[x for k,x in outs if k=='新消息']
at=lambda who,n: [x[0] for x in stamp if x[1]==who][n:n+1] or [1e9]
ok('场面：插话的时候命令正在跑',at('主会话',1)[0]+1<at('用户',1)[0]<at('主会话',2)[0]-1 and '42' in g(2),False)
ok('场面：插的话进了会话',any('put a map on it' in x for x in main[2:]),False)
ok('插话以前递的任务书里还没有新要求','held this back' in g(1) and 'Blue' in g(1) and 'A map' not in g(1))
ok('插话以后，局外人在下一个动作以前就看到了',len(news)>1 and 'put a map on it' in news[-1])
ok('下一个动作先被拦下，递的是含新要求的任务书','held this back' in g(3) and 'A map of the way there' in g(3))
ok('放行：读过以后写下了','File created successfully' in g(4),False)
ok('停下时局外人看得到两句话',any(k=='停下' and 'put a map on it' in x and 'never red' in x for k,x in outs))
stop_in=next((x for k,x in outs if k=='停下'),'')
said=stop_in.partition('# What they said')[2].partition('\n# ')[0]
ok('插的话在记录里算用户说的','put a map on it' in said and '[2]' in said)
if OFF: print(f'对照：没装插件，靠钩子的 {n} 项红了 {len(red)} 项')
for x in stamp: print('  ',*x)
if '-v' in sys.argv:
    print(said)
    import glob
    for f in glob.glob(T+'/claude/projects/*/*.jsonl'):
        for l in open(f,encoding='utf-8'):
            if 'put a map on it' in l: print('记录:',l[:900])
if '-v' in sys.argv: print(g(2)[:800]); print(g(3)[:800]); print(notes); print(open(T+'/hub/log.txt',encoding='utf-8').read()[-1500:] if os.path.exists(T+'/hub/log.txt') else os.listdir(T+'/hub') if os.path.exists(T+'/hub') else '没有 hub'); print(p.stderr.read()[-600:].decode('utf-8','replace'))
for _ in range(20): # 假模型留到最后才关：后台还有在记树的，没人答它就一直占着文件
    shutil.rmtree('\\\\?\\'+T.replace('/','\\'),ignore_errors=True) # 路径会超过 260 个字符
    if not os.path.exists(T): break
    time.sleep(1)
print('临时目录还在' if os.path.exists(T) else '临时目录已删')
