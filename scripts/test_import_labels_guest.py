#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-or-later
"""Run the real Android import-label reader against small Java framework fixtures.
This tests policy/resource selection, not whether a vendor permits app_process."""
import base64
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

SRC=Path(__file__).resolve().parents[1]/'internal/emu/gameimport/applabels/AppLabels.java'
FIX={
'android/os/Looper': 'public class Looper { public static void prepareMainLooper(){} }',
'android/util/Base64':'public class Base64 { public static final int NO_WRAP=2; public static String encodeToString(byte[] b,int f){return java.util.Base64.getEncoder().encodeToString(b);} }',
'android/content/Intent': '''public class Intent { public static final String ACTION_MAIN="MAIN", CATEGORY_LAUNCHER="LAUNCHER";
 public String pkg; public Intent(String a){} public Intent(Intent a){} public Intent addCategory(String c){return this;} public Intent setPackage(String p){pkg=p; return this;} }''',
'android/content/res/Configuration':'public class Configuration {public String lang; public Configuration(String l){lang=l;}}',
'android/content/res/Resources':'''public class Resources {
 public static class NotFoundException extends RuntimeException{}
 private final Configuration config; public Resources(Configuration c){config=c;}
 public CharSequence getText(int id){if(id==1)return "zh".equals(config.lang)?"应用名称":"Application";
 if(id==2)return "zh".equals(config.lang)?"桌面别名":"Launcher alias";throw new NotFoundException();}}''',
'android/content/pm/PackageItemInfo':'public class PackageItemInfo {public CharSequence nonLocalizedLabel; public int labelRes; public String name,packageName;}',
'android/content/pm/ApplicationInfo':'public class ApplicationInfo extends PackageItemInfo {public static final int FLAG_SYSTEM=1;public int flags;}',
'android/content/pm/ActivityInfo':'public class ActivityInfo extends PackageItemInfo {public ApplicationInfo applicationInfo;}',
'android/content/pm/ResolveInfo':'public class ResolveInfo {public ActivityInfo activityInfo;public ResolveInfo(ActivityInfo a){activityInfo=a;}}',
'android/app/ActivityThread':'''public class ActivityThread {public static ActivityThread systemMain(){return new ActivityThread();}
 public android.content.Context getSystemContext(){return new android.content.Context();}}''',
'android/app/IActivityManager':'''public interface IActivityManager {android.content.res.Configuration getConfiguration();}''',
'android/app/ActivityManager':'''public class ActivityManager {public static IActivityManager getService(){return ()->new android.content.res.Configuration(System.getProperty("fixture.locale","zh"));}}''',
'android/content/Context':'''import android.content.pm.*;import android.content.res.*;
public class Context {Configuration conf=new Configuration("en");public Context(){} public Context(Configuration c){conf=c;}
 public Context createPackageContext(String pkg,int flags)throws PackageManager.NameNotFoundException{if(flags!=0)throw new AssertionError("code loaded");
 if(pkg.equals("com.disappeared"))throw new PackageManager.NameNotFoundException();return new Context(conf);}
 public Context createConfigurationContext(Configuration c){return new Context(c);}public Resources getResources(){return new Resources(conf);}
 public PackageManager getPackageManager(){return new PackageManager();}}''',
'android/content/pm/PackageManager':'''import java.util.*;import android.content.Intent;
public class PackageManager {public static class NameNotFoundException extends Exception{}
 public List<ApplicationInfo> getInstalledApplications(int flags){
 List<ApplicationInfo> out=new ArrayList<>();for(String id:new String[]{"alias","app","literal","bad","none","chooser","primary","disappeared","system","twin"}){
 ApplicationInfo a=new ApplicationInfo();a.packageName="com."+id;
 if(id.equals("system"))a.flags=1;
 a.labelRes=id.equals("none")?0:1;if(id.equals("literal")){a.nonLocalizedLabel=" 文字 ";a.labelRes=99;}out.add(a);}return out;}
 private ResolveInfo entry(String pkg,String component,int id,String value){
 ActivityInfo a=new ActivityInfo();a.name=component;a.packageName=pkg;a.applicationInfo=new ApplicationInfo();a.labelRes=id;a.nonLocalizedLabel=value;
 return new ResolveInfo(a);}
 public List<ResolveInfo> queryIntentActivities(Intent i,int flags){return Arrays.asList(entry("com.alias","MainAlias",2,null),entry("com.bad","Broken",99,null),
 entry("com.chooser","ZZ",0,"Z"),entry("com.chooser","AA",0,"A"),entry("com.primary","AA",0,"A"),
 entry("com.primary","ZZ",0,"Z"),entry("com.twin","Twin",2,null));}
 public ResolveInfo resolveActivity(Intent i,int flags){return i.pkg.equals("com.primary")?entry(i.pkg,"ZZ",0,"Z"):entry("android","Resolver",0,"System chooser");}}''',
}

with TemporaryDirectory() as temp:
    wd=Path(temp)
    files=[]
    for key,source in FIX.items():
        path=wd/(key+'.java');path.parent.mkdir(parents=True,exist_ok=True)
        path.write_text('package '+key[:key.rindex('/')].replace('/','.')+';\n'+source,encoding='utf-8')
        files.append(str(path))
    subprocess.run(['javac','-encoding','UTF-8','--release','8','-Xlint:-options','-d',temp,str(SRC),*files],check=True)
    for lang,alias,application in [('zh','桌面别名','应用名称'),('en','Launcher alias','Application')]:
        raw=subprocess.check_output(['java','-Dfixture.locale='+lang,'-cp',temp,'org.modavd.importer.AppLabels'],text=True)
        rows={pkg:base64.b64decode(text).decode() for pkg,text in (line.split('\t') for line in raw.splitlines())}
        expected={'com.'+k:v for k,v in dict(alias=alias,app=application,literal='文字',bad=application,chooser='A',primary='Z',twin=alias).items()}
        assert rows==expected,(lang,rows,expected)
        print(lang,': localized alias, application fallback, literal, missing/broken resource, preferred activity, stable chooser, duplicate names, disappearing/system package: OK')
