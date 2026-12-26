# 真的 claude 程序 + 真模型 + 本机装好的插件：第一句写完一样就掐断，第二句换话题，看先前欠的补没补上。
# 花真额度：约 0.5 美元、3 分钟。状态写在临时目录，不进用户的统计。会话记录留在 ~/.claude/projects，不自己删。
# 用法：python -X utf8 真会话.py。最后打印插件日志和交出的文件
import glob,json,os,subprocess,sys,tempfile,threading,time,shutil
S=tempfile.mkdtemp(prefix='agent-hub-real-'); W=S+'/work'; os.makedirs(W+'/.git'); os.makedirs(S+'/home')
for f in glob.glob(os.path.expanduser('~/.agent-hub/compact-*')): shutil.copy(f,S+'/home') # 没有这几个标记，插件会去改用户的设置
open(W+'/水费.csv','w',encoding='utf-8').write('户号,上月,本月\n101,412,425\n102,388,396\n201,1007,1031\n202,655,655\n301,982,7\n302,276,290\n')
env=dict(os.environ,AGENT_HUB_HOME=S+'/home'); env.pop('AGENT_HUB_OFF',None)
EXE=shutil.which('claude')
t0=time.time()
def say(*a): print(f'{time.time()-t0:5.0f}s',*a,flush=True)
def run(text,extra,cut=None):
    p=subprocess.Popen([EXE,'-p','--output-format','stream-json','--verbose','--permission-mode','acceptEdits','--model','claude-opus-5-6',*extra],cwd=W,env=env,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.STDOUT)
    p.stdin.write(text.encode()); p.stdin.close()
    threading.Timer(240,p.kill).start()
    sid=None; wrote=set()
    for l in p.stdout:
        try: r=json.loads(l)
        except: say('？',l[:200]); continue
        sid=r.get('session_id') or sid
        if r.get('type')=='assistant':
            for x in r['message']['content']:
                if x['type']=='text': say('会话说：',x['text'][:900])
                if x['type']=='tool_use':
                    i=x['input']; say('动作',x['name'],str(i.get('file_path') or i.get('command') or list(i))[:160])
                    if x['name']=='Write': wrote.add(x['id'])
        elif r.get('type')=='user' and isinstance(r['message']['content'],list):
            for x in r['message']['content']:
                if isinstance(x,dict) and x.get('type')=='tool_result':
                    c=x['content'] if isinstance(x['content'],str) else ' '.join(y.get('text','') for y in x['content'])
                    say('  结果','错' if x.get('is_error') else '好',c[:260].replace('\n',' / '))
                    if cut and x['tool_use_id'] in wrote and not x.get('is_error'):
                        p.kill(); say('—— 这里被打断 ——'); return sid
        elif r.get('type')=='system' and r.get('subtype') not in('init','thinking_tokens'): say('系统',json.dumps(r,ensure_ascii=False)[:300])
        elif r.get('type')=='result': say('完',r.get('subtype'),'轮数',r.get('num_turns'),'美元',r.get('total_cost_usd'))
    return sid
sid=run('楼里 10 月 12 号停水，早八点到下午五点，修主管。帮我写份通知贴楼道，存成 通知.md。再写条短的我发业主群，存成 群消息.txt，六十个字以内。两份都写上提前接好水。通知里别写我的电话，去年写了被打爆了。',[],cut=True)
say('文件',os.listdir(W))
run('水费.csv 里是这个月各户的表，帮我算算每户该交多少，一吨四块一，存成 应收.csv。',['--resume',sid])
say('文件',os.listdir(W))
print(open(S+'/home/log.txt',encoding='utf-8').read())
for f in('通知.md','群消息.txt','应收.csv'): print('==',f); print(open(W+'/'+f,encoding='utf-8-sig').read() if os.path.exists(W+'/'+f) else '没有')
shutil.rmtree(S,ignore_errors=True)
