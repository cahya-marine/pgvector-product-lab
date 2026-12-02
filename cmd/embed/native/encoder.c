#include "encoder.h"
#include <onnxruntime_c_api.h>
#include <math.h>
#include <stdio.h>

extern int tokenizer_init(void);
extern int tokenize(const char *, int64_t *);
static const OrtApi *ort;
static OrtEnv *env;
static OrtSession *session;
static OrtMemoryInfo *memory;
#define CHECK(expr) do { OrtStatus *s = (expr); if(s){ fprintf(stderr,"ONNX: %s\n",ort->GetErrorMessage(s)); ort->ReleaseStatus(s); goto cleanup; } } while(0)

int encoder_init(int threads) {
    OrtSessionOptions *options=NULL;
    int rc=-1;
    if(tokenizer_init()!=0) return -1;
    ort=OrtGetApiBase()->GetApi(ORT_API_VERSION);
    CHECK(ort->CreateEnv(ORT_LOGGING_LEVEL_WARNING,"products",&env));
    CHECK(ort->CreateSessionOptions(&options));
    CHECK(ort->SetIntraOpNumThreads(options,threads));
    CHECK(ort->SetInterOpNumThreads(options,1));
    CHECK(ort->AddSessionConfigEntry(options,"session.intra_op.allow_spinning","0"));
    CHECK(ort->CreateSession(env,"/model/model.onnx",options,&session));
    CHECK(ort->CreateCpuMemoryInfo(OrtArenaAllocator,OrtMemTypeDefault,&memory));
    rc=0;
cleanup:
    if(options) ort->ReleaseSessionOptions(options);
    return rc;
}

int encoder_run(const char *text,float *result) {
    int64_t ids[96],mask[96],types[96]={0};
    int n=tokenize(text,ids);
    if(n<=0) return -1;
    for(int i=0;i<n;i++) mask[i]=1;
    int64_t shape[]={1,n};
    int64_t *data[]={ids,mask,types};
    const char *names[]={"input_ids","attention_mask","token_type_ids"};
    const char *output_name="last_hidden_state";
    OrtValue *inputs[3]={0},*output=NULL;
    OrtTensorTypeAndShapeInfo *info=NULL;
    size_t count=0;
    float *hidden=NULL;
    int rc=-1;
    for(int i=0;i<3;i++)
        CHECK(ort->CreateTensorWithDataAsOrtValue(memory,data[i],n*sizeof(int64_t),shape,2,ONNX_TENSOR_ELEMENT_DATA_TYPE_INT64,&inputs[i]));
    CHECK(ort->Run(session,NULL,names,(const OrtValue *const*)inputs,3,&output_name,1,&output));
    CHECK(ort->GetTensorTypeAndShape(output,&info));
    CHECK(ort->GetTensorShapeElementCount(info,&count));
    if(count!=(size_t)n*384) goto cleanup;
    CHECK(ort->GetTensorMutableData(output,(void**)&hidden));
    double norm=0;
    for(int j=0;j<384;j++){
        float sum=0;
        for(int i=0;i<n;i++) sum+=hidden[384*i+j];
        result[j]=sum/n;
        norm+=(double)result[j]*result[j];
    }
    if(!isfinite(norm) || norm<=0) goto cleanup;
    norm=sqrt(norm);
    for(int j=0;j<384;j++) result[j]/=norm;
    rc=0;
cleanup:
    if(info) ort->ReleaseTensorTypeAndShapeInfo(info);
    if(output) ort->ReleaseValue(output);
    for(int i=0;i<3;i++) if(inputs[i]) ort->ReleaseValue(inputs[i]);
    return rc;
}
